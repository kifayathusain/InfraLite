package registry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestRegistryCredentialsRestartRotateAndUnavailable(t *testing.T) {
	ctx := context.Background()
	cfg := platform.Config{Mode: "demo", DataDir: t.TempDir()}
	path := filepath.Join(cfg.DataDir, "key")
	if err := platform.InitKey(path); err != nil {
		t.Fatal(err)
	}
	if err := platform.InitKey(path); err == nil {
		t.Fatal("overwrote existing key")
	}
	open := func() *Service {
		t.Helper()
		db, err := platform.OpenState(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		s, err := New(db, platform.NewSecrets(path), nil, DemoProbe{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	name, host := "Docker Hub", "docker.io"
	item, err := s.save(ctx, platform.Administrator, "request", "", input{Name: &name, Host: &host, Credentials: &Credential{Username: "user-private-fixture", Password: "password-private-fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	disk, err := os.ReadFile(filepath.Join(cfg.DataDir, "state.db"))
	if err != nil || strings.Contains(string(disk), "private-fixture") {
		t.Fatalf("plaintext found or read failed: %v", err)
	}
	s.db.Close()
	s = open()
	defer s.db.Close()
	c, err := s.Credentials(ctx, item.ID, host)
	if err != nil || c.Password != "password-private-fixture" {
		t.Fatalf("could not decrypt after restart: %v", err)
	}
	if _, err = s.Credentials(ctx, item.ID, "ghcr.io"); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted wrong host")
	}
	if _, err = s.save(ctx, platform.Administrator, "request", item.ID, input{ExpectedRevision: item.Revision, Credentials: &Credential{Username: "test-user", Password: "rotated"}}); err != nil {
		t.Fatal(err)
	}
	c, err = s.Credentials(ctx, item.ID, host)
	if err != nil || c.Password != "rotated" {
		t.Fatal("rotation failed", err)
	}
	wrong := filepath.Join(cfg.DataDir, "wrong")
	if err = platform.InitKey(wrong); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{wrong, ""} {
		s.secrets = platform.NewSecrets(key)
		if _, err = s.Credentials(ctx, item.ID, host); !errors.Is(err, platform.ErrKeyUnavailable) {
			t.Fatal("bad key accepted", err)
		}
		if _, err = s.Get(ctx, item.ID); err != nil {
			t.Fatal("metadata unavailable", err)
		}
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestCredentialsNeverFollowRedirectOrUntrustedRealm(t *testing.T) {
	for _, tc := range []struct {
		status    int
		challenge string
	}{
		{307, ""},
		{401, `Bearer realm="https://different.example/token",service="registry"`},
	} {
		count := 0
		d := NewDistribution(testTransport(func(r *http.Request) (*http.Response, error) {
			count++
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"https://different.example"}, "Www-Authenticate": {tc.challenge}}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}))
		if err := d.Probe(context.Background(), "ghcr.io", Credential{Username: "u", Password: "p"}); err == nil || count != 1 {
			t.Fatalf("unexpected probe result %v requests=%d", err, count)
		}
	}
}
