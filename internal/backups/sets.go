package backups

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Artifact struct {
	Name     string `json:"name"`
	Bytes    int64  `json:"bytes"`
	Checksum string `json:"checksum"`
}
type SetManifest struct {
	ID          string     `json:"id"`
	BackupID    string     `json:"backupId"`
	Consistency string     `json:"consistency"`
	Artifacts   []Artifact `json:"artifacts"`
}
type SetRequest struct {
	BackupID     string   `json:"backupId"`
	Files        []string `json:"files"`
	IncludeState bool     `json:"includeState"`
}

func (s *Service) SetRoot(root string) { s.setRoot = root }
func validPath(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\:") && !strings.Contains(strings.ToLower(name), "pgdata")
}
func copyArtifact(source io.Reader, dir, name string) (Artifact, error) {
	if !validPath(name) {
		return Artifact{}, errors.New("invalid artifact path")
	}
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return Artifact{}, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Artifact{}, err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), source)
	err = errors.Join(err, f.Sync(), f.Close())
	return Artifact{Name: name, Bytes: n, Checksum: hex.EncodeToString(h.Sum(nil))}, err
}
func (s *Service) createSet(ctx context.Context, id string, in SetRequest) error {
	if !idPattern.MatchString(id) || len(in.Files) > 100 {
		return errors.New("invalid set selection")
	}
	b, err := s.get(ctx, in.BackupID)
	if err != nil {
		return errors.New("database backup unavailable")
	}
	if b.Format == globalsFormat {
		return errors.New("select a database archive, not globals")
	}
	dump, err := s.verifiedFile(ctx, b)
	if err != nil {
		return err
	}
	defer dump.Close()
	if err = os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(s.dir, "set-*.partial")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	m := SetManifest{ID: id, BackupID: b.ID, Consistency: "crash-consistent files; logical database snapshot taken separately", Artifacts: []Artifact{}}
	name := "database.dump"
	if b.Format == encryptedFormat {
		name += ".enc"
	}
	a, err := copyArtifact(dump, dir, name)
	if err != nil {
		return err
	}
	m.Artifacts = append(m.Artifacts, a)
	if len(in.Files) > 0 {
		if s.setRoot == "" || !filepath.IsAbs(s.setRoot) {
			return errors.New("approved application file root unavailable")
		}
		root, err := os.OpenRoot(s.setRoot)
		if err != nil {
			return err
		}
		defer root.Close()
		for _, name := range in.Files {
			if !validPath(name) {
				return errors.New("invalid selected path")
			}
			// Reject symlinks in every component, in addition to os.Root confinement.
			parts := strings.Split(name, "/")
			for i := range parts {
				info, e := root.Lstat(strings.Join(parts[:i+1], "/"))
				if e != nil || info.Mode()&os.ModeSymlink != 0 {
					return errors.New("selected path is unavailable or a symlink")
				}
			}
			f, err := root.Open(name)
			if err != nil {
				return err
			}
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() {
				f.Close()
				return errors.New("only regular files can be selected")
			}
			a, err := copyArtifact(f, dir, "files/"+name)
			f.Close()
			if err != nil {
				return err
			}
			m.Artifacts = append(m.Artifacts, a)
		}
	}
	if in.IncludeState {
		path, err := filepath.Abs(filepath.Join(dir, "state.db"))
		if err != nil {
			return err
		}
		if _, err = s.db.ExecContext(ctx, "VACUUM INTO ?", path); err != nil {
			return errors.New("consistent SQLite snapshot failed")
		}
		if err = os.Chmod(path, 0600); err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			return err
		}
		m.Artifacts = append(m.Artifacts, Artifact{Name: "state.db", Bytes: n, Checksum: hex.EncodeToString(h.Sum(nil))})
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0600); err != nil {
		return err
	}
	final := filepath.Join(s.dir, "set-"+id)
	if _, err = os.Stat(final); !errors.Is(err, os.ErrNotExist) {
		return errors.New("set already exists")
	}
	if err = os.Rename(dir, final); err != nil {
		return err
	}
	if _, err = s.db.ExecContext(ctx, "INSERT INTO application_backup_sets VALUES(?,?,?,?)", id, b.ID, string(raw), time.Now().Unix()); err != nil {
		return errors.New("set finalized but catalog registration failed")
	}
	return nil
}
func (s *Service) stageSet(ctx context.Context, id, jobID string) error {
	if !idPattern.MatchString(id) || !idPattern.MatchString(jobID) {
		return errors.New("invalid set")
	}
	var raw string
	if err := s.db.QueryRowContext(ctx, "SELECT manifest FROM application_backup_sets WHERE id=?", id).Scan(&raw); err != nil {
		return errors.New("set unavailable")
	}
	var m SetManifest
	if json.Unmarshal([]byte(raw), &m) != nil || m.ID != id || len(m.Artifacts) == 0 {
		return errors.New("invalid manifest")
	}
	root, err := os.OpenRoot(filepath.Join(s.dir, "set-"+id))
	if err != nil {
		return err
	}
	defer root.Close()
	manifestFile, err := root.Open("manifest.json")
	if err != nil {
		return errors.New("set manifest missing")
	}
	saved, err := io.ReadAll(io.LimitReader(manifestFile, 1<<20))
	manifestFile.Close()
	if err != nil || string(saved) != raw {
		return errors.New("set manifest differs from catalog")
	}
	staging, err := os.MkdirTemp(s.dir, "restore-*.partial")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staging)
	for _, a := range m.Artifacts {
		if !validPath(a.Name) {
			return errors.New("unsafe artifact path")
		}
		info, err := root.Lstat(a.Name)
		if err != nil || !info.Mode().IsRegular() {
			return errors.New("artifact missing or unsafe")
		}
		f, err := root.Open(a.Name)
		if err != nil {
			return err
		}
		got, err := copyArtifact(f, staging, a.Name)
		f.Close()
		if err != nil || got != a {
			return errors.New("artifact checksum or size mismatch")
		}
	}
	if err = os.WriteFile(filepath.Join(staging, "manifest.json"), []byte(raw), 0600); err != nil {
		return err
	}
	return os.Rename(staging, filepath.Join(s.dir, "staged-"+jobID))
}
func (s *Service) setRoutes(r chi.Router) {
	r.Post("/backup-sets/{id}/restore", func(w http.ResponseWriter, r *http.Request) {
		var in SetRestoreRequest
		if !platform.Decode(w, r, &in) {
			return
		}
		in.SetID = chi.URLParam(r, "id")
		if !idPattern.MatchString(in.SetID) || !idPattern.MatchString(in.InstanceID) || in.Database == "" || len(in.Database) > 63 || in.Database != in.ConfirmName {
			platform.Problem(w, r, 422, "invalid_restore", "Select and confirm a new database.")
			return
		}
		s.submit(w, r, "backup.set-restore", "postgres:"+in.InstanceID, in)
	})
	r.Get("/backup-sets", func(w http.ResponseWriter, r *http.Request) {
		rows, err := s.db.QueryContext(r.Context(), "SELECT manifest FROM application_backup_sets ORDER BY created_at DESC LIMIT 200")
		if err != nil {
			problem(w, r, err)
			return
		}
		defer rows.Close()
		items := []SetManifest{}
		for rows.Next() {
			var raw string
			var m SetManifest
			if rows.Scan(&raw) != nil || json.Unmarshal([]byte(raw), &m) != nil {
				platform.Problem(w, r, 503, "set_unavailable", "Set manifest unavailable.")
				return
			}
			items = append(items, m)
		}
		if rows.Err() != nil {
			problem(w, r, rows.Err())
			return
		}
		platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
	})
	r.Post("/backup-sets", func(w http.ResponseWriter, r *http.Request) {
		var in SetRequest
		if !platform.Decode(w, r, &in) {
			return
		}
		if !idPattern.MatchString(in.BackupID) || len(in.Files) > 100 {
			platform.Problem(w, r, 422, "invalid_set", "Select a verified database backup and approved files.")
			return
		}
		s.submit(w, r, "backup.set", "backup:"+in.BackupID, in)
	})
	r.Post("/backup-sets/{id}/stage", func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		if !idPattern.MatchString(id) {
			platform.Problem(w, r, 422, "invalid_set", "Invalid set.")
			return
		}
		s.submit(w, r, "backup.stage", "set:"+id, struct{}{})
	})
}

type SetRestoreRequest struct {
	SetID       string `json:"setId"`
	InstanceID  string `json:"instanceId"`
	Database    string `json:"database"`
	ConfirmName string `json:"confirmName"`
}

func (s *Service) restoreSet(ctx context.Context, jobID string, in SetRestoreRequest) error {
	if !idPattern.MatchString(in.SetID) || !idPattern.MatchString(in.InstanceID) || in.Database == "" || len(in.Database) > 63 || in.Database != in.ConfirmName {
		return errors.New("confirm new target database")
	}
	var backupID string
	if err := s.db.QueryRowContext(ctx, "SELECT backup_id FROM application_backup_sets WHERE id=?", in.SetID).Scan(&backupID); err != nil {
		return errors.New("set unavailable")
	}
	b, err := s.get(ctx, backupID)
	if err != nil {
		return err
	}
	if err = s.stageSet(ctx, in.SetID, jobID); err != nil {
		return err
	}
	name := "database.dump"
	if b.Format == encryptedFormat {
		name += ".enc"
	}
	return s.restoreFrom(ctx, RestoreRequest{BackupID: b.ID, InstanceID: in.InstanceID, Database: in.Database, ConfirmName: in.ConfirmName}, filepath.Join(s.dir, "staged-"+jobID, name))
}
