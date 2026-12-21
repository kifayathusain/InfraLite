package platform

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type failingNotice struct{ called chan JobNotice }

func (f failingNotice) Send(_ context.Context, n JobNotice) error {
	f.called <- n
	return errors.New("unavailable")
}
func TestJobNotificationFailureDoesNotChangeOutcome(t *testing.T) {
	db, err := OpenState(t.Context(), Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j := NewJobs(db, nil, func(error) {})
	called := make(chan JobNotice, 1)
	j.ConfigureNotifications(failingNotice{called})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); j.RunNotifications(ctx) }()
	defer func() { cancel(); <-done }()
	item, err := j.Submit(ctx, Administrator, "fixture", "secret-target", "fixture", "fixture", map[string]string{"secret": "only fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if err = j.transition(ctx, item.ID, "queued", "running", "running"); err != nil {
		t.Fatal(err)
	}
	if err = j.transition(ctx, item.ID, "running", "succeeded", "finished"); err != nil {
		t.Fatal(err)
	}
	select {
	case notice := <-called:
		if notice.ID != item.ID || notice.State != "succeeded" {
			t.Fatal(notice)
		}
	case <-time.After(time.Second):
		t.Fatal("missing notice")
	}
	var state string
	if err = db.QueryRowContext(ctx, "SELECT state FROM jobs WHERE id=?", item.ID).Scan(&state); err != nil || state != "succeeded" {
		t.Fatal(state, err)
	}
}
func TestWebhookRetryIsBounded(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Idempotency-Key") != "fixture:succeeded" {
			t.Error("missing idempotency key")
		}
		calls.Add(1)
		w.WriteHeader(503)
	}))
	defer server.Close()
	w, err := NewWebhook(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	w.client = server.Client()
	if err = w.Send(t.Context(), JobNotice{ID: "fixture", State: "succeeded"}); err == nil || calls.Load() != 3 {
		t.Fatal(err, calls.Load())
	}
}
