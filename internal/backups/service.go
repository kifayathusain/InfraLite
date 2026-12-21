package backups

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/postgres"
	"github.com/shirou/gopsutil/v4/disk"
)

type Source interface {
	BackupConnection(context.Context, string, string) (postgres.BackupSource, error)
	RestoreMaintenance(context.Context, string) (postgres.BackupSource, error)
	CreateRestoreDatabase(context.Context, string, string) (postgres.BackupSource, error)
}
type Service struct {
	db           *sql.DB
	jobs         *platform.Jobs
	source       Source
	tools        Tools
	dir          string
	cloud        *GCS
	setRoot      string
	secrets      platform.Secrets
	scheduleMu   sync.Mutex
	expiryMu     sync.RWMutex
	cleanupImage string
}

func New(db *sql.DB, jobs *platform.Jobs, source Source, tools Tools, dir string) *Service {
	return &Service{db: db, jobs: jobs, source: source, tools: tools, dir: dir}
}

type Request struct {
	InstanceID    string `json:"instanceId"`
	Database      string `json:"database"`
	ScheduleID    string `json:"scheduleId,omitempty"`
	DestinationID string `json:"destinationId,omitempty"`
	Encrypt       bool   `json:"encrypt,omitempty"`
	Globals       bool   `json:"globals,omitempty"`
}
type Backup struct {
	ID                 string    `json:"id"`
	InstanceID         string    `json:"instanceId"`
	Database           string    `json:"database"`
	SourceVersion      string    `json:"sourceVersion"`
	Major              int       `json:"sourceMajor"`
	ToolVersion        string    `json:"toolVersion"`
	Format             string    `json:"format"`
	Bytes              int64     `json:"bytes"`
	Checksum           string    `json:"checksum"`
	Verification       string    `json:"verification"`
	CreatedAt          time.Time `json:"createdAt"`
	ScheduleID         string    `json:"scheduleId,omitempty"`
	RemoteDestination  string    `json:"remoteDestination,omitempty"`
	RemoteGeneration   string    `json:"remoteGeneration,omitempty"`
	PendingDestination string    `json:"pendingDestination,omitempty"`
	LocalExpired       bool      `json:"localExpired"`
}

const baseColumns = "id,instance_id,database_name,source_version,source_major,tool_version,format,bytes,checksum,verification,created_at,schedule_id"
const columns = baseColumns + ",remote_destination,remote_generation,local_expired," +
	"COALESCE((SELECT destination_id FROM backup_uploads WHERE backup_id=backup_sets.id),'')"

type scanner interface{ Scan(...any) error }

func scan(row scanner) (Backup, error) {
	var b Backup
	var created int64
	err := row.Scan(&b.ID, &b.InstanceID, &b.Database, &b.SourceVersion, &b.Major, &b.ToolVersion, &b.Format, &b.Bytes, &b.Checksum, &b.Verification, &created, &b.ScheduleID, &b.RemoteDestination, &b.RemoteGeneration, &b.LocalExpired, &b.PendingDestination)
	b.CreatedAt = time.Unix(created, 0).UTC()
	return b, err
}

var idPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func (s *Service) path(id string) string { return filepath.Join(s.dir, id+".dump") }
func (s *Service) get(ctx context.Context, id string) (Backup, error) {
	if !idPattern.MatchString(id) {
		return Backup{}, sql.ErrNoRows
	}
	return scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM backup_sets WHERE id=?", id))
}
func (s *Service) backup(ctx context.Context, id string, req Request) (Backup, error) {
	if !idPattern.MatchString(id) || s.tools == nil || s.source == nil {
		return Backup{}, errors.New("backup integration unavailable")
	}
	var source postgres.BackupSource
	var err error
	if req.Globals {
		source, err = s.source.RestoreMaintenance(ctx, req.InstanceID)
	} else {
		source, err = s.source.BackupConnection(ctx, req.InstanceID, req.Database)
	}
	if err != nil {
		return Backup{}, errors.New("database connection or identity check failed")
	}
	dump, toolVersion := s.tools.Dump, s.tools.Version
	if req.Globals {
		g, ok := s.tools.(globalsTools)
		if !ok {
			return Backup{}, errors.New("globals tool unavailable")
		}
		dump, toolVersion = g.Globals, g.GlobalsVersion
	}
	version, major, err := toolVersion(ctx)
	if err != nil {
		return Backup{}, err
	}
	if major < source.Major {
		return Backup{}, errors.New("PostgreSQL client must be at least the source major version")
	}
	if err = os.MkdirAll(s.dir, 0700); err != nil {
		return Backup{}, errors.New("backup directory unavailable")
	}
	usage, err := disk.UsageWithContext(ctx, s.dir)
	if err != nil || source.Size < 0 || usage.Free < uint64(source.Size)+(16<<20) {
		return Backup{}, errors.New("insufficient backup storage")
	}
	f, err := os.CreateTemp(s.dir, "backup-*.partial")
	if err != nil {
		return Backup{}, errors.New("cannot create private backup file")
	}
	defer os.Remove(f.Name())
	hash := sha256.New()
	err = dump(ctx, source, io.MultiWriter(f, hash))
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return Backup{}, errors.New("dump failed; no backup published")
	}
	info, err := os.Stat(f.Name())
	if err != nil || info.Size() == 0 {
		return Backup{}, errors.New("empty dump")
	}
	if req.Globals {
		if err = checkGlobals(f.Name()); err != nil {
			return Backup{}, err
		}
	} else {
		if err = s.tools.List(ctx, f.Name()); err != nil {
			return Backup{}, errors.New("archive listing failed")
		}
	}
	b := Backup{ID: id, InstanceID: req.InstanceID, Database: req.Database, SourceVersion: source.Version, Major: source.Major, ToolVersion: version, Format: "pg-custom", Bytes: info.Size(), Checksum: hex.EncodeToString(hash.Sum(nil)), Verification: "archive_checked", CreatedAt: time.Now().UTC(), ScheduleID: req.ScheduleID}
	finalPath := f.Name()
	if req.Encrypt || req.Globals {
		var encryptedPath string
		encryptedPath, b.Bytes, b.Checksum, err = s.protect(id, f.Name())
		if err != nil {
			return Backup{}, err
		}
		defer os.Remove(encryptedPath)
		finalPath = encryptedPath
		b.Format = encryptedFormat
		if req.Globals {
			b.Format = globalsFormat
			b.Database = "[cluster globals]"
			b.Verification = "globals_exported"
		}
	}
	if _, err = os.Lstat(s.path(id)); !errors.Is(err, os.ErrNotExist) {
		return Backup{}, errors.New("backup ID already exists")
	}
	if err = os.Rename(finalPath, s.path(id)); err != nil {
		return Backup{}, errors.New("backup could not be finalized")
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO backup_sets("+baseColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)", b.ID, b.InstanceID, b.Database, b.SourceVersion, b.Major, b.ToolVersion, b.Format, b.Bytes, b.Checksum, b.Verification, b.CreatedAt.Unix(), b.ScheduleID)
	if err != nil {
		_ = os.Remove(s.path(id))
		return Backup{}, errors.New("backup metadata unavailable")
	}
	return b, nil
}
func (s *Service) verifiedFile(ctx context.Context, b Backup) (*os.File, error) {
	if b.LocalExpired {
		return nil, errors.New("local copy expired; use the recorded cloud copy")
	}
	return s.verifiedFileAt(ctx, b, s.path(b.ID))
}
func (s *Service) verifiedFileAt(ctx context.Context, b Backup, path string) (*os.File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	good := false
	defer func() {
		if !good {
			f.Close()
		}
	}()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != b.Bytes {
		return nil, errors.New("backup size differs")
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil || hex.EncodeToString(h.Sum(nil)) != b.Checksum {
		return nil, errors.New("backup checksum differs")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	archive, cleanup, err := s.archivePath(b, f)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if b.Format != globalsFormat && (s.tools == nil || s.tools.List(ctx, archive) != nil) {
		return nil, errors.New("archive listing failed")
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	good = true
	return f, nil
}
func (s *Service) Execute(ctx context.Context, j platform.Job) platform.JobResult {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	var err error
	switch j.Operation {
	case "backup.create":
		var req Request
		if err = json.Unmarshal(j.Payload, &req); err == nil {
			var b Backup
			b, err = s.backup(ctx, j.ID, req)
			if err == nil {
				if req.DestinationID != "" {
					err = s.upload(ctx, b.ID, req.DestinationID)
					if err == nil {
						err = s.retainCloud(ctx, b, req.DestinationID)
					}
				}
				if err == nil {
					err = s.retain(ctx, b)
				}
			}
		}
	case "backup.set-restore":
		var req SetRestoreRequest
		if err = json.Unmarshal(j.Payload, &req); err == nil {
			err = s.restoreSet(ctx, j.ID, req)
		}
	case "backup.set":
		var req SetRequest
		if err = json.Unmarshal(j.Payload, &req); err == nil {
			err = s.createSet(ctx, j.ID, req)
		}
	case "backup.stage":
		err = s.stageSet(ctx, j.Target[len("set:"):], j.ID)
	case "backup.restore":
		var req RestoreRequest
		if err = json.Unmarshal(j.Payload, &req); err == nil {
			err = s.restore(ctx, req)
		}
	case "backup.cloud-delete":
		var req cloudDeleteRequest
		if err = json.Unmarshal(j.Payload, &req); err == nil {
			if "backup:"+req.ConfirmID != j.Target {
				return platform.JobResult{State: "failed", Message: "Cloud cleanup target changed."}
			}
			err = s.deleteCloud(ctx, req)
		}
	case "backup.upload":
		var req struct {
			DestinationID string `json:"destinationId"`
		}
		if err = json.Unmarshal(j.Payload, &req); err == nil {
			err = s.upload(ctx, j.Target[len("backup:"):], req.DestinationID)
		}
	case "backup.verify":
		var b Backup
		b, err = s.get(ctx, j.Target[len("backup:"):])
		if err == nil {
			var f *os.File
			f, err = s.verifiedFile(ctx, b)
			if err == nil {
				f.Close()
			}
		}
	default:
		err = errors.New("unsupported backup operation")
	}
	if err != nil {
		return platform.JobResult{State: "failed", Message: err.Error()}
	}
	return platform.JobResult{State: "succeeded", Message: "Recovery operation completed. See backup history for verification level."}
}
func (s *Service) Register(r chi.Router) {
	s.scheduleRoutes(r)
	s.cloudRoutes(r)
	s.restoreRoutes(r)
	s.setRoutes(r)
	r.Get("/backups", s.list)
	r.Post("/backups", s.create)
	r.Post("/backups/import", s.importRoute)
	r.Get("/backups/{id}/download", s.download)
	r.Post("/backups/{id}/verify", s.verify)
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, e := strconv.Atoi(raw)
		if e != nil || n < 1 || n > 200 {
			platform.Problem(w, r, 400, "invalid_limit", "Invalid limit.")
			return
		}
		limit = n
	}
	rows, err := s.db.QueryContext(r.Context(), "SELECT "+columns+" FROM backup_sets WHERE id>? ORDER BY id LIMIT ?", r.URL.Query().Get("cursor"), limit+1)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	items := []Backup{}
	for rows.Next() {
		b, e := scan(rows)
		if e != nil {
			problem(w, r, e)
			return
		}
		items = append(items, b)
	}
	if rows.Err() != nil {
		problem(w, r, rows.Err())
		return
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		next = items[len(items)-1].ID
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status := 503
	if errors.Is(err, sql.ErrNoRows) {
		status = 404
	} else if errors.Is(err, platform.ErrJobConflict) {
		status = 409
	}
	platform.Problem(w, r, status, "backup_error", "Backup operation unavailable, not found, or conflicting. Check the current state.")
}
func (s *Service) submit(w http.ResponseWriter, r *http.Request, op, target string, payload any) {
	// A retention check and its deletion run together. Reject submissions
	// during that window so a restore cannot acquire a copy being deleted.
	if !s.expiryMu.TryRLock() {
		problem(w, r, platform.ErrJobConflict)
		return
	}
	defer s.expiryMu.RUnlock()
	var backupID string
	requiresLocal := true
	switch in := payload.(type) {
	case RestoreRequest:
		backupID, requiresLocal = in.BackupID, !in.UseCloud
	case SetRequest:
		backupID = in.BackupID
	default:
		if id, ok := strings.CutPrefix(target, "backup:"); ok {
			backupID = id
		}
	}
	if backupID != "" {
		b, err := s.get(r.Context(), backupID)
		if err != nil {
			problem(w, r, err)
			return
		}
		if (requiresLocal && b.LocalExpired) || (!requiresLocal && b.RemoteDestination == "") {
			platform.Problem(w, r, 409, "copy_unavailable", "The selected backup copy is unavailable.")
			return
		}
	}
	j, err := s.jobs.Submit(r.Context(), platform.Actor(r.Context()), op, target, r.Header.Get("Idempotency-Key"), w.Header().Get("X-Request-ID"), payload)
	if err != nil {
		problem(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+j.ID)
	platform.JSON(w, 202, map[string]string{"jobId": j.ID, "state": j.State})
}
func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var in Request
	if !platform.Decode(w, r, &in) {
		return
	}
	if !idPattern.MatchString(in.InstanceID) || (!in.Globals && in.Database == "") || len(in.Database) > 63 || in.ScheduleID != "" || in.DestinationID != "" {
		platform.Problem(w, r, 422, "invalid_backup", "Select an instance and database.")
		return
	}
	s.submit(w, r, "backup.create", "postgres:"+in.InstanceID, in)
}
func (s *Service) verify(w http.ResponseWriter, r *http.Request) {
	b, err := s.get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	s.submit(w, r, "backup.verify", "backup:"+b.ID, struct{}{})
}
func (s *Service) download(w http.ResponseWriter, r *http.Request) {
	b, err := s.get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if b.LocalExpired {
		platform.Problem(w, r, 409, "copy_unavailable", "The local copy expired. The recorded cloud copy can be selected for restore.")
		return
	}
	f, err := s.verifiedFile(r.Context(), b)
	if err != nil {
		platform.Problem(w, r, 409, "backup_integrity", "Backup integrity check failed.")
		return
	}
	defer f.Close()
	if err = platform.Audit(r.Context(), s.db, platform.Actor(r.Context()), "backup.download", b.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
		problem(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/octet-stream")
	name := b.ID + ".dump"
	if b.Format != "pg-custom" {
		name += ".enc"
	}
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	http.ServeContent(w, r, name, b.CreatedAt, f)
}
