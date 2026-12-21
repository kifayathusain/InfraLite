package platform

import (
	"context"
	"testing"
)

func TestJobRecoveryDoesNotReplay(t *testing.T) {
	ctx := context.Background()
	cfg := Config{Mode: "demo", DataDir: t.TempDir()}
	db, err := OpenState(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	never := func(context.Context, Job) JobResult { t.Fatal("interrupted job replayed"); return JobResult{} }
	jobs := NewJobs(db, never, func(err error) { t.Error(err) })
	first, err := jobs.Submit(ctx, Administrator, "container.remove", "first", "request-1", "req", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := jobs.transition(ctx, first.ID, "queued", "running", "started"); err != nil {
		t.Fatal(err)
	}
	second, err := jobs.Submit(ctx, Administrator, "container.stop", "second", "request-2", "req", nil)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = OpenState(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	jobs = NewJobs(db, never, func(err error) { t.Error(err) })
	if err := jobs.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{first.ID: "needs_review", second.ID: "cancelled"} {
		var state string
		if err := db.QueryRow("SELECT state FROM jobs WHERE id=?", id).Scan(&state); err != nil || state != want {
			t.Errorf("%s: %s %v", id, state, err)
		}
	}
}
