package backups

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type RestoreRequest struct {
	BackupID    string `json:"backupId"`
	InstanceID  string `json:"instanceId"`
	Database    string `json:"database"`
	ConfirmName string `json:"confirmName"`
	UseCloud    bool   `json:"useCloud,omitempty"`
}

func (s *Service) restore(ctx context.Context, in RestoreRequest) error {
	return s.restoreFrom(ctx, in, "")
}
func (s *Service) restoreFrom(ctx context.Context, in RestoreRequest, staged string) error {
	if !idPattern.MatchString(in.BackupID) || !idPattern.MatchString(in.InstanceID) || in.ConfirmName != in.Database || in.Database == "" || len(in.Database) > 63 || s.tools == nil {
		return errors.New("select a backup and confirm a new database name")
	}
	b, err := s.get(ctx, in.BackupID)
	if err != nil {
		return errors.New("backup not found")
	}
	if b.Format == globalsFormat {
		return errors.New("globals exports require separate SQL review; never restored automatically")
	}
	var f *os.File
	if in.UseCloud {
		var cleanup func()
		f, cleanup, err = s.fetchCloud(ctx, b)
		if err == nil {
			defer cleanup()
		}
	} else if staged != "" {
		f, err = s.verifiedFileAt(ctx, b, staged)
	} else {
		f, err = s.verifiedFile(ctx, b)
	}
	if err != nil {
		return err
	}
	defer f.Close()
	archive, cleanup, err := s.archivePath(b, f)
	if err != nil {
		return err
	}
	defer cleanup()
	target, err := s.source.RestoreMaintenance(ctx, in.InstanceID)
	if err != nil {
		return errors.New("target cluster identity or connection check failed")
	}
	_, major, err := s.tools.Version(ctx)
	if err != nil {
		return err
	}
	if target.Major < b.Major || major < b.Major {
		return errors.New("target or client PostgreSQL version is older than source")
	}
	// The restore source is trusted, locally generated and hash checked. No
	// existing target is changed. A failed staging database is retained for review.
	target, err = s.source.CreateRestoreDatabase(ctx, in.InstanceID, in.Database)
	if err != nil {
		return errors.New("new database creation failed; existing databases were not replaced")
	}
	if err = s.tools.Restore(ctx, target, archive); err != nil {
		return errors.New("restore failed; newly created database retained for review, source unchanged")
	}
	if _, err = s.db.ExecContext(ctx, "UPDATE backup_sets SET restored_at=strftime('%s','now'),verification='restore_completed' WHERE id=?", b.ID); err != nil {
		return errors.New("restore completed but verification catalog update failed")
	}
	return nil
}
func (s *Service) restoreRoutes(r chi.Router) {
	r.Post("/restores", func(w http.ResponseWriter, r *http.Request) {
		var in RestoreRequest
		if !platform.Decode(w, r, &in) {
			return
		}
		if !idPattern.MatchString(in.BackupID) || !idPattern.MatchString(in.InstanceID) || in.ConfirmName != in.Database || len(in.Database) == 0 || len(in.Database) > 63 || strings.ContainsRune(in.Database, 0) {
			platform.Problem(w, r, 422, "invalid_restore", "Select a backup and type the new database name.")
			return
		}
		if _, err := s.get(r.Context(), in.BackupID); err != nil {
			problem(w, r, err)
			return
		}
		s.submit(w, r, "backup.restore", "postgres:"+in.InstanceID, in)
	})
}
