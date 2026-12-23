package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestRemovalGuardsWithValidConfirmation(t *testing.T) {
	s := NewService(NewDemo(), "demo")
	s.confirmKey = platform.RandomToken()
	c := Container{ID: demoContainer, Name: "fixture", State: "exited", Ownership: "managed"}
	c.Revision = revision(c)
	a := Change{Action: "remove", ExpectedRevision: c.Revision, ConfirmName: c.Name, Confirmation: s.confirmation(platform.Administrator, "remove", c.ID, c.Revision)}
	if err := s.validateChange(t.Context(), platform.Administrator, c, a); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"self", "compose", "replacement", "drifted", "discovered", "operator-controlled"} {
		t.Run(kind, func(t *testing.T) {
			target := c
			switch kind {
			case "compose":
				target.ComposeProject = "external"
			case "replacement":
				target.ID = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
			default:
				target.Ownership = kind
			}
			target.Revision = revision(target)
			if err := s.validateChange(t.Context(), platform.Administrator, target, a); err == nil {
				t.Fatal("accepted protected target")
			}
		})
	}
}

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

func TestBulkLifecycleReturnsIndependentResults(t *testing.T) {
	ctx := t.Context()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	demo := NewDemo()
	s := NewService(demo, "demo")
	s.EnableLifecycle(db, demo, nil, func(err error) { t.Error(err) })
	selfID := strings.Repeat("3", 64)
	self, err := s.current(ctx, selfID)
	if err != nil {
		t.Fatal(err)
	}
	managed, err := s.current(ctx, demoContainer)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{"action": "start", "targets": []map[string]string{
		{"id": managed.ID, "expectedRevision": managed.Revision},
		{"id": self.ID, "expectedRevision": self.Revision},
	}})
	if err != nil {
		t.Fatal(err)
	}
	run := func() []bulkResult {
		t.Helper()
		r := httptest.NewRequest("POST", "/containers/bulk-actions", strings.NewReader(string(body)))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Idempotency-Key", "bulk-lifecycle-fixture")
		w := httptest.NewRecorder()
		s.bulk(w, r)
		var out struct{ Results []bulkResult }
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Results) != 2 {
			t.Fatalf("bulk response %d %s", w.Code, w.Body)
		}
		return out.Results
	}
	first := run()
	if first[0].JobID == "" || first[0].Error != "" || first[1].JobID != "" || first[1].Error == "" {
		t.Fatalf("missing independent result: %+v", first)
	}
	if replay := run(); replay[0].JobID != first[0].JobID {
		t.Fatalf("bulk retry changed the queued job: %+v", replay)
	}
}
