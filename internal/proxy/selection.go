package proxy

import (
	"context"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"net/http"
	"time"
)

type candidates interface {
	OperatorSelected() bool
	Candidates(context.Context) ([]docker.Item, error)
	InspectCandidate(context.Context, string) (docker.CaddyTarget, error)
}

func (s *Service) selection(ctx context.Context) (string, error) {
	var saved string
	err := s.mutate.db.QueryRowContext(ctx, "SELECT COALESCE((SELECT value FROM settings WHERE key='caddy.inspection'),'')").Scan(&saved)
	return saved, err
}
func (s *Service) target(ctx context.Context) (docker.CaddyTarget, error) {
	if c, ok := s.runtime.(candidates); ok && !c.OperatorSelected() && s.mutate != nil && s.mutate.db != nil {
		id, err := s.selection(ctx)
		if err != nil {
			return docker.CaddyTarget{}, err
		}
		return c.InspectCandidate(ctx, id)
	}
	return s.runtime.Inspect(ctx)
}
func (s *Service) targets(w http.ResponseWriter, r *http.Request) {
	c, ok := s.runtime.(candidates)
	if !ok || c.OperatorSelected() || s.mutate == nil || s.mutate.db == nil {
		platform.JSON(w, 200, map[string]bool{"editable": false})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	saved, err := s.selection(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	items, err := c.Candidates(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"editable": true, "selected": saved, "items": items})
}
func (s *Service) selectTarget(w http.ResponseWriter, r *http.Request) {
	c, ok := s.runtime.(candidates)
	if !ok || c.OperatorSelected() || s.mutate == nil || s.mutate.db == nil {
		problem(w, r, ErrUnsafe)
		return
	}
	var in struct {
		ID       string `json:"id"`
		Expected string `json:"expected"`
		Save     bool   `json:"save"`
	}
	if !platform.Decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	var version string
	if in.ID != "" {
		target, err := c.InspectCandidate(ctx, in.ID)
		if err != nil || target.ID != in.ID || target.Explicit {
			problem(w, r, ErrUnsafe)
			return
		}
		version, err = s.runtime.Version(ctx, target)
		if err != nil {
			problem(w, r, err)
			return
		}
	}
	if in.Save {
		s.mutate.mu.Lock()
		defer s.mutate.mu.Unlock()
		saved, err := s.selection(ctx)
		if err != nil || saved != in.Expected {
			problem(w, r, ErrDrift)
			return
		}
		tx, err := s.mutate.db.BeginTx(ctx, nil)
		if err != nil {
			problem(w, r, err)
			return
		}
		defer tx.Rollback()
		if _, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES('caddy.inspection',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", in.ID); err != nil {
			problem(w, r, err)
			return
		}
		if err = platform.Audit(ctx, tx, platform.Actor(ctx), "proxy.selection", in.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil || tx.Commit() != nil {
			problem(w, r, ErrUnavailable)
			return
		}
	}
	platform.JSON(w, 200, map[string]string{"version": version})
}
