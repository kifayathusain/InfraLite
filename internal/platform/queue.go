package platform

import (
	"context"
	"errors"
	"net/http"
	"time"
)

func Queue(w http.ResponseWriter, r *http.Request, jobs *Jobs, operation, target string, payload any) {
	item, err := jobs.Submit(r.Context(), Actor(r.Context()), operation, target, r.Header.Get("Idempotency-Key"), w.Header().Get("X-Request-ID"), payload)
	if err != nil {
		if errors.Is(err, ErrJobConflict) {
			Problem(w, r, 409, "job_conflict", "A conflicting job is already queued or the idempotency key was used.")
			return
		}
		Problem(w, r, 503, "jobs_unavailable", "Job state is unavailable.")
		return
	}
	w.Header().Set("Location", "/api/v1/jobs/"+item.ID)
	JSON(w, 202, map[string]string{"jobId": item.ID, "state": item.State})
}

func (j *Jobs) Progress(ctx context.Context, id, message string) {
	tx, err := j.DB.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	now := time.Now().UTC()
	changed, err := tx.ExecContext(ctx, "UPDATE jobs SET message=?,updated_at=? WHERE id=? AND state='running'", message, now.Unix(), id)
	if err != nil {
		return
	}
	if count, _ := changed.RowsAffected(); count != 1 {
		return
	}
	if jobEvent(ctx, tx, id, "running", message, now) == nil {
		_ = tx.Commit()
	}
}
