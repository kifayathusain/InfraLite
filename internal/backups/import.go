package backups

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/postgres"
)

const maxImport = 128 << 20

type archiveInspector interface {
	ArchiveSource(context.Context, string) (string, int, error)
}

// Extract source version from the bounded pg_restore listing. The archive
// contents are not executed during inspection.
func (CLI) ArchiveSource(ctx context.Context, path string) (string, int, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", 0, err
	}
	out := &listHeader{}
	if err = tool(ctx, "pg_restore", postgres.BackupSource{}, out, "--list", "--", absolute); err != nil {
		return "", 0, err
	}
	scanner := bufio.NewScanner(strings.NewReader(string(out.header)))
	for scanner.Scan() {
		line := scanner.Text()
		if _, version, ok := strings.Cut(line, "Dumped from database version: "); ok {
			v := regexp.MustCompile("^[0-9]+(?:[.][0-9]+)*").FindString(version)
			major, _ := strconv.Atoi(strings.Split(v, ".")[0])
			if major > 0 {
				return v, major, nil
			}
		}
	}
	return "", 0, errors.New("archive source version unavailable")
}

type listHeader struct{ header []byte }

func (h *listHeader) Write(p []byte) (int, error) {
	n := min(len(p), max(0, 65536-len(h.header)))
	h.header = append(h.header, p[:n]...)
	return len(p), nil
}

func (s *Service) importArchive(ctx context.Context, instance, database, checksum string, r io.Reader) (Backup, error) {
	if !idPattern.MatchString(instance) || database == "" || len(database) > 63 || strings.ContainsRune(database, 0) || !idPattern.MatchString(checksum) {
		return Backup{}, errors.New("invalid import metadata")
	}
	var exists int
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM postgres_instances WHERE id=?", instance).Scan(&exists); err != nil || exists != 1 {
		return Backup{}, errors.New("registered source instance required")
	}
	inspector, ok := s.tools.(archiveInspector)
	if !ok {
		return Backup{}, errors.New("archive inspection unavailable")
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return Backup{}, err
	}
	f, err := os.CreateTemp(s.dir, "import-*.partial")
	if err != nil {
		return Backup{}, err
	}
	defer os.Remove(f.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, maxImport+1))
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil || n == 0 || n > maxImport || hex.EncodeToString(h.Sum(nil)) != checksum {
		return Backup{}, errors.New("archive size or checksum rejected")
	}
	archive, err := os.Open(f.Name())
	if err != nil {
		return Backup{}, err
	}
	var magic [5]byte
	_, err = io.ReadFull(archive, magic[:])
	archive.Close()
	if err != nil || string(magic[:]) != "PGDMP" {
		return Backup{}, errors.New("custom PostgreSQL archive required")
	}
	source, major, err := inspector.ArchiveSource(ctx, f.Name())
	if err != nil {
		return Backup{}, errors.New("archive source inspection failed")
	}
	version, clientMajor, err := s.tools.Version(ctx)
	if err != nil || clientMajor < major {
		return Backup{}, errors.New("compatible client required")
	}
	if err = s.tools.List(ctx, f.Name()); err != nil {
		return Backup{}, errors.New("archive list rejected")
	}
	b := Backup{ID: platform.RandomToken(), InstanceID: instance, Database: database, SourceVersion: source, Major: major, ToolVersion: version, Format: "pg-custom", Bytes: n, Checksum: checksum, Verification: "archive_checked", CreatedAt: time.Now().UTC()}
	if _, err = os.Lstat(s.path(b.ID)); !errors.Is(err, os.ErrNotExist) {
		return Backup{}, errors.New("backup ID collision")
	}
	if err = os.Rename(f.Name(), s.path(b.ID)); err != nil {
		return Backup{}, err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO backup_sets("+baseColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", b.ID, b.InstanceID, b.Database, b.SourceVersion, b.Major, b.ToolVersion, b.Format, b.Bytes, b.Checksum, b.Verification, b.CreatedAt.Unix(), b.ScheduleID)
	if err != nil {
		os.Remove(s.path(b.ID))
		return Backup{}, err
	}
	return b, nil
}
func (s *Service) importRoute(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Confirm-Trusted-Archive") != "yes" || r.Header.Get("Content-Type") != "application/octet-stream" {
		platform.Problem(w, r, 422, "trust_required", "Only import a trusted PostgreSQL custom archive.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	b, err := s.importArchive(ctx, r.Header.Get("X-Backup-Instance"), r.Header.Get("X-Backup-Database"), r.Header.Get("X-Backup-SHA256"), http.MaxBytesReader(w, r.Body, maxImport))
	if err != nil {
		platform.Problem(w, r, 422, "import_failed", "Import rejected: check archive, checksum, size and client compatibility.")
		return
	}
	if err = platform.Audit(ctx, s.db, platform.Actor(ctx), "backup.import", b.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 201, b)
}
