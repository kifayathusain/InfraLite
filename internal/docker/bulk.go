package docker

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

type bulkInput struct {
	Action  string `json:"action"`
	Targets []struct {
		ID       string `json:"id"`
		Revision string `json:"expectedRevision"`
	} `json:"targets"`
}

type bulkResult struct {
	ID    string `json:"id"`
	JobID string `json:"jobId,omitempty"`
	Error string `json:"error,omitempty"`
}

func (s *Service) bulk(w http.ResponseWriter, r *http.Request) {
	var input bulkInput
	if !platform.Decode(w, r, &input) {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if (input.Action != "start" && input.Action != "stop" && input.Action != "restart") || len(input.Targets) < 1 || len(input.Targets) > 10 || len(strings.TrimSpace(key)) < 8 || len(key) > 128 {
		platform.Problem(w, r, 422, "invalid_bulk", "Choose start, stop or restart for up to ten containers and provide an idempotency key.")
		return
	}
	seen := map[string]bool{}
	for _, target := range input.Targets {
		if !containerID.MatchString(target.ID) || len(target.Revision) != 64 || seen[target.ID] {
			platform.Problem(w, r, 422, "invalid_bulk_target", "Provide distinct full container IDs and current revisions.")
			return
		}
		seen[target.ID] = true
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	out := make([]bulkResult, 0, len(input.Targets))
	for _, target := range input.Targets {
		change := Change{Action: input.Action, ExpectedRevision: target.Revision}
		operation := "container." + change.Action
		actor := platform.Actor(ctx)
		targetKey := digest([]string{key, target.ID})
		job, found, err := s.jobs.Existing(ctx, actor, operation, target.ID, targetKey, change)
		if err == nil && !found {
			var c Container
			c, err = s.current(ctx, target.ID)
			if err == nil {
				err = s.validateChange(ctx, actor, c, change)
			}
			if err == nil {
				job, err = s.jobs.Submit(ctx, actor, operation, target.ID, targetKey, w.Header().Get("X-Request-ID"), change)
			}
		}
		item := bulkResult{ID: target.ID, JobID: job.ID}
		if err != nil {
			item.Error = safeError(err)
		}
		out = append(out, item)
	}
	platform.JSON(w, 202, map[string]any{"results": out})
}
