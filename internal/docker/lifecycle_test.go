package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestLifecycleAndPreservedVolume(t *testing.T) {
	ctx := context.Background()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	demo := NewDemo()
	service := NewService(demo, "demo")
	jobs := service.EnableLifecycle(db, demo, nil, func(err error) { t.Error(err) })
	worker, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); jobs.Run(worker) }()
	defer func() { cancel(); <-done }()
	perform := func(action, want string) {
		t.Helper()
		c, err := service.current(ctx, demoContainer)
		if err != nil {
			t.Fatal(err)
		}
		change := Change{Action: action, ExpectedRevision: c.Revision}
		if action == "remove" {
			change.ConfirmName = c.Name
			change.Confirmation = service.confirmation(platform.Administrator, "remove", c.ID, c.Revision)
		}
		job, err := jobs.Submit(ctx, platform.Administrator, "container."+action, c.ID, "idempotency-"+action, "req", change)
		if err != nil {
			t.Fatal(err)
		}
		replay, found, err := jobs.Existing(ctx, platform.Administrator, "container."+action, c.ID, "idempotency-"+action, change)
		if err != nil || !found || replay.ID != job.ID {
			t.Fatal("idempotent request did not return original job", err)
		}
		if _, _, err := jobs.Existing(ctx, platform.Administrator, "container."+action, c.ID, "idempotency-"+action, Change{}); !errors.Is(err, platform.ErrJobConflict) {
			t.Fatal("changed payload was accepted", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			var state, message string
			if err := db.QueryRow("SELECT state,message FROM jobs WHERE id=?", job.ID).Scan(&state, &message); err != nil {
				t.Fatal(err)
			}
			if state == "succeeded" {
				break
			}
			if state == "failed" || state == "needs_review" || time.Now().After(deadline) {
				t.Fatalf("%s: %s %s", action, state, message)
			}
			time.Sleep(10 * time.Millisecond)
		}
		c, err = service.current(ctx, demoContainer)
		if want == "removed" && errors.Is(err, ErrMissing) {
			return
		}
		if err != nil || c.State != want {
			t.Fatalf("%s: %s %v", action, c.State, err)
		}
	}
	original, err := service.current(ctx, demoContainer)
	if err != nil {
		t.Fatal(err)
	}
	perform("start", "running")
	current, err := service.current(ctx, demoContainer)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.validateChange(ctx, platform.Administrator, current, Change{Action: "pause", ExpectedRevision: original.Revision}); !errors.Is(err, ErrConflict) {
		t.Fatal("stale state was accepted", err)
	}
	for _, id := range []string{"2222222222222222222222222222222222222222222222222222222222222222", "3333333333333333333333333333333333333333333333333333333333333333"} {
		c, err := service.current(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(Change{Action: "remove", ExpectedRevision: c.Revision})
		result := service.execute(ctx, platform.Job{Operation: "container.remove", Target: id, Payload: raw})
		if result.State != "failed" {
			t.Fatalf("unsafe removal accepted: %+v", result)
		}
	}
	perform("pause", "paused")
	perform("resume", "running")
	perform("restart", "running")
	perform("stop", "exited")
	perform("remove", "removed")
	if _, ok := demo.volumes["demo-data"]; !ok {
		t.Fatal("attached data volume removed")
	}
}
func TestDemoLogCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	demo := NewDemo()
	source, err := demo.Logs(ctx, demoContainer, LogOptions{Follow: true, Stream: "stdout", Tail: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Body.Close()
	buffer := make([]byte, 64)
	if _, err := source.Body.Read(buffer); err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan error, 1)
	go func() { _, err := source.Body.Read(buffer); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled log reader remained open")
	}
}
