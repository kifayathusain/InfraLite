package compose

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

func (s *Service) observed(p stored, fingerprint string, items []ContainerView) string {
	mac := hmac.New(sha256.New, []byte(s.key))
	raw, _ := json.Marshal([]any{p.ID, p.Revision, fingerprint, ids(items)})
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

type editInput struct {
	Revision int    `json:"expectedRevision"`
	Observed string `json:"observedRevision,omitempty"`
	Config   string `json:"config,omitempty"`
}

func (s *Service) busy(ctx context.Context, id string) error {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE target=? AND state IN ('queued','running')", "compose:"+id).Scan(&count)
	if err == nil && count != 0 {
		return ErrDrift
	}
	return err
}
func (s *Service) hold(w http.ResponseWriter, r *http.Request) bool {
	if s.mutations.TryLock() {
		return true
	}
	problem(w, r, ErrDrift)
	return false
}
func (s *Service) refresh(w http.ResponseWriter, r *http.Request) { s.edit(w, r, false) }
func (s *Service) update(w http.ResponseWriter, r *http.Request)  { s.edit(w, r, true) }
func (s *Service) edit(w http.ResponseWriter, r *http.Request, replace bool) {
	var in editInput
	if !platform.Decode(w, r, &in) {
		return
	}
	if !s.hold(w, r) {
		return
	}
	defer s.mutations.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	p, err := s.get(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if p.Revision != in.Revision {
		problem(w, r, ErrDrift)
		return
	}
	if err = s.busy(ctx, p.ID); err != nil {
		problem(w, r, err)
		return
	}
	d, err := s.load(p.Name, p.Source)
	if err != nil {
		problem(w, r, err)
		return
	}
	groups, err := s.groups(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	current := groups[p.Name]
	if err = matches(d.spec, current); err != nil {
		problem(w, r, err)
		return
	}
	if !hmac.Equal([]byte(in.Observed), []byte(s.observed(p, d.fingerprint, current))) {
		problem(w, r, ErrDrift)
		return
	}
	if replace {
		if !p.Created || p.fingerprint != d.fingerprint || !slices.Equal(ids(current), p.observed) {
			problem(w, r, ErrDrift)
			return
		}
		configuration, fingerprint, err := parse(p.Name, filepath.Dir(d.file), []byte(in.Config))
		if err != nil {
			problem(w, r, err)
			return
		}
		// Up does not delete services removed from an existing stack. Keep the source explicit.
		if err = matches(configuration, current); err != nil {
			problem(w, r, err)
			return
		}
		previous, err := s.load(p.Name, p.Source)
		if err != nil || previous.file != d.file || previous.fingerprint != d.fingerprint {
			problem(w, r, ErrDrift)
			return
		}
		if err = atomicFile(d.file, []byte(in.Config)); err != nil {
			problem(w, r, err)
			return
		}
		d.spec, d.fingerprint = configuration, fingerprint
	}
	encoded, _ := json.Marshal(ids(current))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback()
	updated, err := tx.ExecContext(ctx, "UPDATE projects SET fingerprint=?,containers=?,revision=revision+1 WHERE id=? AND revision=?", d.fingerprint, encoded, p.ID, p.Revision)
	if err != nil {
		problem(w, r, err)
		return
	}
	if count, _ := updated.RowsAffected(); count != 1 {
		problem(w, r, ErrDrift)
		return
	}
	if err = platform.Audit(ctx, tx, platform.Actor(ctx), "compose.configure", p.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
		problem(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		problem(w, r, err)
		return
	}
	p.Revision++
	p.Containers, p.Services = current, views(d.spec)
	platform.JSON(w, 200, p.Project)
}
func atomicFile(file string, contents []byte) error {
	writer, err := os.CreateTemp(filepath.Dir(file), ".infralite-compose-")
	if err != nil {
		return err
	}
	name := writer.Name()
	defer os.Remove(name)
	if _, err = writer.Write(contents); err != nil {
		_ = writer.Close()
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	return os.Rename(name, file)
}
