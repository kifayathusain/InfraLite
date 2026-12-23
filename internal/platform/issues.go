package platform

import (
	"context"
	"database/sql"
	"github.com/go-chi/chi/v5"
	"net/http"
	"time"
)

// ObserveIssue requires a definite observation. Skip calls when data is missing.
func ObserveIssue(ctx context.Context, db *sql.DB, now time.Time, condition, target, evidence string, active bool) error {
	if !active {
		_, err := db.ExecContext(ctx, "UPDATE issues SET resolved=? WHERE condition=? AND target=? AND resolved IS NULL", now.Unix(), condition, target)
		return err
	}
	_, err := db.ExecContext(ctx, `INSERT INTO issues(condition,target,evidence,first_seen,last_seen) VALUES(?,?,?,?,?)
ON CONFLICT(condition,target) DO UPDATE SET
first_seen=CASE WHEN resolved IS NULL THEN first_seen ELSE excluded.first_seen END,
acknowledged=CASE WHEN resolved IS NULL THEN acknowledged ELSE 0 END,
last_seen=excluded.last_seen,evidence=excluded.evidence,resolved=NULL`, condition, target, evidence, now.Unix(), now.Unix())
	return err
}

func RegisterIssues(r chi.Router, db *sql.DB) {
	fail := func(w http.ResponseWriter, r *http.Request) {
		Problem(w, r, 503, "issues_unavailable", "Issue history unavailable.")
	}
	r.Get("/issues", func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.QueryContext(r.Context(), "SELECT id,condition,target,evidence,first_seen,last_seen,acknowledged,resolved FROM issues ORDER BY resolved IS NULL DESC,acknowledged,last_seen DESC LIMIT 200")
		if err != nil {
			fail(w, r)
			return
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var id, first, last int64
			var resolved *int64
			var ack bool
			var condition, target, evidence string
			if rows.Scan(&id, &condition, &target, &evidence, &first, &last, &ack, &resolved) != nil {
				fail(w, r)
				return
			}
			items = append(items, map[string]any{"id": id, "condition": condition, "target": target, "evidence": evidence, "first": first, "last": last, "acknowledged": ack, "resolved": resolved})
		}
		if rows.Err() != nil {
			fail(w, r)
			return
		}
		JSON(w, 200, map[string]any{"items": items})
	})
	r.Post("/issues/{id}/acknowledge", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			First int64 `json:"first"`
		}
		if !Decode(w, r, &input) {
			return
		}
		res, err := db.ExecContext(r.Context(), "UPDATE issues SET acknowledged=1 WHERE id=? AND first_seen=? AND resolved IS NULL", chi.URLParam(r, "id"), input.First)
		if err != nil {
			fail(w, r)
			return
		}
		if n, _ := res.RowsAffected(); n != 1 {
			Problem(w, r, 409, "changed", "Refresh issue history.")
			return
		}
		w.WriteHeader(204)
	})
}
