package platform

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
)

var ErrJobConflict = errors.New("job conflict")
var jobKey = regexp.MustCompile("^[a-zA-Z0-9_.:-]{1,128}$")

type Job struct {
	ID        string    `json:"id"`
	Actor     string    `json:"actor"`
	Operation string    `json:"operation"`
	Target    string    `json:"target"`
	State     string    `json:"state"`
	Message   string    `json:"message"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Payload   []byte    `json:"-"`
	requestID string
}
type JobResult struct {
	State   string
	Message string
}
type Jobs struct {
	Observe  func(context.Context, Job) string
	DB       *sql.DB
	Execute  func(context.Context, Job) JobResult
	LogError func(error)
	wake     chan struct{}
	streams  chan struct{}
	sender   NoticeSender
	notices  chan JobNotice
}

func NewJobs(db *sql.DB, execute func(context.Context, Job) JobResult, logError func(error)) *Jobs {
	return &Jobs{DB: db, Execute: execute, LogError: logError, wake: make(chan struct{}, 1), streams: make(chan struct{}, 8)}
}
func (j *Jobs) notify() {
	select {
	case j.wake <- struct{}{}:
	default:
	}
}

func (j *Jobs) Submit(ctx context.Context, actor, operation, target, key, requestID string, payload any) (Job, error) {
	var item Job
	if key == "" {
		key = RandomToken()
	}
	if !jobKey.MatchString(key) {
		return item, ErrJobConflict
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return item, err
	}
	tx, err := j.DB.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	var existing []byte
	var existingTarget string
	err = tx.QueryRowContext(ctx, "SELECT id,target,payload,state FROM jobs WHERE actor=? AND operation=? AND idempotency_key=?", actor, operation, key).Scan(&item.ID, &existingTarget, &existing, &item.State)
	if err == nil {
		if existingTarget != target || !bytes.Equal(existing, raw) {
			return Job{}, ErrJobConflict
		}
		return item, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return item, err
	}
	var active int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE target=? AND state IN ('queued','running')", target).Scan(&active); err != nil {
		return item, err
	}
	if active > 0 {
		return item, ErrJobConflict
	}
	var queued int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE state='queued'").Scan(&queued); err != nil {
		return item, err
	}
	if queued >= 32 {
		return item, ErrJobConflict
	}
	now := time.Now().UTC()
	item = Job{ID: RandomToken(), Actor: actor, Operation: operation, Target: target, State: "queued", CreatedAt: now, UpdatedAt: now}
	if _, err = tx.ExecContext(ctx, `INSERT INTO jobs(id,actor,operation,target,idempotency_key,payload,request_id,state,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,'queued',?,?)`, item.ID, actor, operation, target, key, raw, requestID, now.Unix(), now.Unix()); err != nil {
		return item, err
	}
	if err = jobEvent(ctx, tx, item.ID, "queued", "Waiting for worker.", now); err != nil {
		return item, err
	}
	if err = tx.Commit(); err != nil {
		return item, err
	}
	j.notify()
	return item, nil
}

func jobEvent(ctx context.Context, tx *sql.Tx, id, state, message string, now time.Time) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO job_events(job_id,state,message,created_at) VALUES(?,?,?,?)", id, state, message, now.Unix())
	return err
}

const jobColumns = "id,actor,operation,target,state,message,created_at,updated_at,payload,request_id"

func readJob(row *sql.Row) (Job, error) {
	var item Job
	var created, updated int64
	err := row.Scan(&item.ID, &item.Actor, &item.Operation, &item.Target, &item.State, &item.Message, &created, &updated, &item.Payload, &item.requestID)
	item.CreatedAt = time.Unix(created, 0).UTC()
	item.UpdatedAt = time.Unix(updated, 0).UTC()
	return item, err
}

func (j *Jobs) transition(ctx context.Context, id, expected, state, message string) error {
	tx, err := j.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	job, err := readJob(tx.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM jobs WHERE id=?", id))
	if err != nil {
		return err
	}
	if job.State != expected {
		return ErrJobConflict
	}
	now := time.Now().UTC()
	if state == "failed" || state == "needs_review" {
		if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO issues(condition,target,evidence,first_seen,last_seen) VALUES('Job',?,?,?,?)", id, job.Operation+" "+state, now.Unix(), now.Unix()); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE jobs SET state=?,message=?,updated_at=? WHERE id=?", state, message, now.Unix(), id); err != nil {
		return err
	}
	if err = jobEvent(ctx, tx, id, state, message, now); err != nil {
		return err
	}
	if state != "running" {
		if err = Audit(ctx, tx, job.Actor, job.Operation, job.Target, state, job.requestID, now); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if state != "running" {
		j.sendNotice(JobNotice{ID: id, State: state})
	}
	return nil
}

// Recover records interrupted actions before the HTTP listener starts. An unverified
// side effect needs operator review. Jobs that never started can be cancelled safely.
func (j *Jobs) Recover(ctx context.Context) error {
	rows, err := j.DB.QueryContext(ctx, "SELECT id,state FROM jobs WHERE state IN ('queued','running') ORDER BY rowid")
	if err != nil {
		return err
	}
	type transition struct{ id, state string }
	var interrupted []transition
	for rows.Next() {
		var item transition
		if err = rows.Scan(&item.id, &item.state); err != nil {
			rows.Close()
			return err
		}
		interrupted = append(interrupted, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, item := range interrupted {
		state, message := "needs_review", "Interrupted while running. Check the observed resource and recovery guidance before resubmitting."
		if item.state == "queued" {
			state, message = "cancelled", "Interrupted before execution. Submit again if still needed."
		}
		if item.state == "running" && j.Observe != nil {
			job, readErr := readJob(j.DB.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM jobs WHERE id=?", item.id))
			if readErr != nil {
				return readErr
			}
			observeCtx, release := context.WithTimeout(ctx, 2*time.Second)
			observation := j.Observe(observeCtx, job)
			release()
			if observation != "" {
				message += " " + observation
			}
		}
		if err = j.transition(ctx, item.id, item.state, state, message); err != nil {
			return err
		}
	}
	return nil
}

func (j *Jobs) Run(ctx context.Context) {
	for ctx.Err() == nil {
		item, err := readJob(j.DB.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM jobs WHERE state='queued' ORDER BY rowid LIMIT 1"))
		if err == nil {
			if err = j.transition(ctx, item.ID, "queued", "running", "Validating current state and applying operation."); err != nil {
				if !errors.Is(err, ErrJobConflict) && ctx.Err() == nil {
					j.LogError(err)
				}
			} else {
				result := j.Execute(ctx, item)
				if ctx.Err() != nil && result.State != "succeeded" {
					result = JobResult{State: "needs_review", Message: "Manager stopped during execution. Inspect the current resource before resubmitting."}
				}
				switch result.State {
				case "succeeded", "failed", "cancelled", "needs_review":
				default:
					result = JobResult{State: "needs_review", Message: "Unexpected operation outcome. Inspect the current resource before resubmitting."}
				}
				finish, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				err = j.transition(finish, item.ID, "running", result.State, result.Message)
				cancel()
				if err != nil {
					j.LogError(err)
				}
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			j.LogError(err)
		}
		select {
		case <-ctx.Done():
		case <-j.wake:
		case <-time.After(2 * time.Second):
		}
	}
}

func (j *Jobs) Register(r chi.Router, auth *Auth) {
	r.Get("/jobs", j.list)
	r.Get("/jobs/{id}", j.get)
	r.Post("/jobs/{id}/cancel", j.cancel)
	r.Get("/jobs/{id}/events", func(w http.ResponseWriter, r *http.Request) { j.events(w, r, auth) })
}
func (j *Jobs) actorJob(r *http.Request) (Job, error) {
	return readJob(j.DB.QueryRowContext(r.Context(), "SELECT "+jobColumns+" FROM jobs WHERE id=? AND actor=?", chi.URLParam(r, "id"), Actor(r.Context())))
}
func (j *Jobs) get(w http.ResponseWriter, r *http.Request) {
	item, err := j.actorJob(r)
	if err != nil {
		jobProblem(w, r, err)
		return
	}
	JSON(w, 200, item)
}
func (j *Jobs) cancel(w http.ResponseWriter, r *http.Request) {
	item, err := j.actorJob(r)
	if err == nil {
		err = j.transition(r.Context(), item.ID, "queued", "cancelled", "Cancelled before execution.")
	}
	if err != nil {
		jobProblem(w, r, err)
		return
	}
	w.WriteHeader(204)
}
func jobProblem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		Problem(w, r, 404, "job_not_found", "Job not found.")
	case errors.Is(err, ErrJobConflict):
		Problem(w, r, 409, "job_conflict", "The job is no longer queued, the target is busy, or this idempotency key already belongs to a different request.")
	default:
		Problem(w, r, 503, "state_unavailable", "Job state is unavailable.")
	}
}
func (j *Jobs) events(w http.ResponseWriter, r *http.Request, auth *Auth) {
	item, err := j.actorJob(r)
	if err != nil {
		jobProblem(w, r, err)
		return
	}
	select {
	case j.streams <- struct{}{}:
		defer func() { <-j.streams }()
	default:
		Problem(w, r, 429, "stream_limit", "Too many active streams.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	after, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	for {
		if !auth.StillSignedIn(r.WithContext(ctx)) {
			return
		}
		rows, err := j.DB.QueryContext(ctx, "SELECT id,state,message FROM job_events WHERE job_id=? AND id>? ORDER BY id LIMIT 50", item.ID, after)
		if err != nil {
			return
		}
		var output bytes.Buffer
		terminal := false
		for rows.Next() {
			var id int64
			var state, message string
			if rows.Scan(&id, &state, &message) != nil {
				break
			}
			data, _ := json.Marshal(map[string]string{"state": state, "message": message})
			fmt.Fprintf(&output, "id: %d\nevent: progress\ndata: %s\n\n", id, data)
			after = id
			terminal = state != "queued" && state != "running"
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return
		}
		if output.Len() == 0 {
			output.WriteString(": heartbeat\n\n")
		}
		if _, err = w.Write(output.Bytes()); err != nil {
			return
		}
		if http.NewResponseController(w).Flush() != nil || terminal {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (j *Jobs) Existing(ctx context.Context, actor, operation, target, key string, payload any) (Job, bool, error) {
	if key == "" {
		return Job{}, false, nil
	}
	if !jobKey.MatchString(key) {
		return Job{}, false, ErrJobConflict
	}
	existing, err := readJob(j.DB.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM jobs WHERE actor=? AND operation=? AND idempotency_key=?", actor, operation, key))
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Job{}, false, err
	}
	if existing.Target != target || !bytes.Equal(existing.Payload, raw) {
		return Job{}, false, ErrJobConflict
	}
	return existing, true, nil
}

func (j *Jobs) list(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			Problem(w, r, 422, "invalid_limit", "Choose a limit between 1 and 200.")
			return
		}
		limit = n
	}
	var before int64
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n <= 0 {
			Problem(w, r, 422, "invalid_cursor", "Invalid job cursor.")
			return
		}
		before = n
	}
	rows, err := j.DB.QueryContext(r.Context(), "SELECT rowid,id,actor,operation,target,state,message,created_at,updated_at FROM jobs WHERE actor=? AND (?=0 OR rowid<?) ORDER BY rowid DESC LIMIT ?", Actor(r.Context()), before, before, limit+1)
	if err != nil {
		jobProblem(w, r, err)
		return
	}
	defer rows.Close()
	items := []Job{}
	var rowIDs []int64
	for rows.Next() {
		var item Job
		var rowid, created, updated int64
		if err = rows.Scan(&rowid, &item.ID, &item.Actor, &item.Operation, &item.Target, &item.State, &item.Message, &created, &updated); err != nil {
			jobProblem(w, r, err)
			return
		}
		item.CreatedAt = time.Unix(created, 0).UTC()
		item.UpdatedAt = time.Unix(updated, 0).UTC()
		items = append(items, item)
		rowIDs = append(rowIDs, rowid)
	}
	if rows.Err() != nil {
		jobProblem(w, r, rows.Err())
		return
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		next = strconv.FormatInt(rowIDs[limit-1], 10)
	}
	JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
