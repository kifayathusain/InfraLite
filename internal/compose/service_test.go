package compose

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type engineFixture struct{ items []docker.Container }

func (e *engineFixture) Containers(context.Context) ([]docker.Container, error) { return e.items, nil }

type runnerFixture struct {
	calls int
	input []byte
}

func (*runnerFixture) Available(context.Context) bool { return true }
func (r *runnerFixture) Apply(_ context.Context, _, _, _ string, input []byte) error {
	r.calls++
	r.input = input
	return nil
}

const sourceFixture = `services:
  app:
    image: alpine:3.23
    command: ["sleep", "60"]
    env_file: ["app.env"]
    ports: ["127.0.0.1:8080:80"]
  worker:
    image: alpine:3.23
    command: ["sleep", "60"]
`

func TestComposeImportAndDrift(t *testing.T) {
	root := t.TempDir()
	for path, data := range map[string]string{"compose.yaml": sourceFixture, "app.env": "TOKEN=fixture-private-value\nTEXT=${LITERAL}\n"} {
		if err := os.WriteFile(filepath.Join(root, path), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	jobs := platform.NewJobs(db, nil, func(error) {})
	engine := &engineFixture{items: []docker.Container{{ID: "app-id", Name: "web", ComposeProject: "example", ComposeService: "app"}, {ID: "worker-id", Name: "worker", ComposeProject: "example", ComposeService: "worker"}}}
	runner := &runnerFixture{}
	s := New(db, jobs, engine, runner, root)
	mux := chi.NewRouter()
	s.Register(mux)
	call := func(method, url, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, url, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, request)
		return response
	}
	before := call(http.MethodGet, "/projects", "")
	if !strings.Contains(before.Body.String(), `"ownership":"discovered"`) {
		t.Fatalf("discovery %s", before.Body)
	}
	check := call(http.MethodPost, "/projects/import", `{"name":"example","source":"compose.yaml","preview":true}`)
	if check.Code != 200 || !strings.Contains(check.Body.String(), "observedRevision") || strings.Contains(check.Body.String(), "fixture-private-value") {
		t.Fatal(check.Body)
	}
	if call(http.MethodPost, "/projects/import", `{"name":"example","source":"compose.yaml","observedRevision":"stale"}`).Code != 409 {
		t.Fatal("accepted stale import")
	}
	added := call(http.MethodPost, "/projects/import", `{"name":"example","source":"compose.yaml"}`)
	var p Project
	if added.Code != 201 || json.Unmarshal(added.Body.Bytes(), &p) != nil || len(p.Services) != 2 || strings.Contains(added.Body.String(), "fixture-private-value") {
		t.Fatalf("import failed or leaked: %d", added.Code)
	}
	job := platform.Job{ID: "fixture", Target: "compose:" + p.ID, Payload: []byte(`{"action":"up","expectedRevision":1}`)}
	if result := s.Execute(ctx, job); result.State != "succeeded" || runner.calls != 1 {
		t.Fatalf("apply: %+v", result)
	}
	if !strings.Contains(string(runner.input), "$${LITERAL}") {
		t.Fatal("literal environment dollar was not escaped")
	}
	if err = os.WriteFile(filepath.Join(root, "app.env"), []byte("TOKEN=changed-externally\n"), 0600); err != nil {
		t.Fatal(err)
	}
	job.Payload = []byte(`{"action":"restart","expectedRevision":2}`)
	if result := s.Execute(ctx, job); result.State != "failed" || runner.calls != 1 {
		t.Fatal("drift caused a write", result)
	}
	preview := call(http.MethodGet, "/projects/"+p.ID+"/preview", "")
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), `"ownership":"drifted"`) || strings.Contains(preview.Body.String(), "changed-externally") {
		t.Fatalf("bad preview: %d %s", preview.Code, preview.Body)
	}
	s.runner = nil
	if listing := call(http.MethodGet, "/projects", ""); listing.Code != 200 || !strings.Contains(listing.Body.String(), `"composeAvailable":false`) {
		t.Fatalf("missing CLI hides inventory: %d", listing.Code)
	}
}
func TestProtectManagerComposeProject(t *testing.T) {
	contents, _, err := parse("manager", t.TempDir(), []byte("services:\n  infralite:\n    image: alpine:3.23\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err = matches(contents, []ContainerView{{Service: "infralite", Protected: true}}); err == nil {
		t.Fatal("manager project is mutable")
	}
}

func TestRejectUnsafeCompose(t *testing.T) {
	root := t.TempDir()
	for _, extra := range []string{
		"    privileged: true\n", "    build: .\n", "    network_mode: host\n", "    pid: host\n",
		"    volumes: [\"/var/run/docker.sock:/socket\"]\n", "    ports: [\"8080:80\"]\n",
		"    env_file: [\"../secrets\"]\n", "    image: duplicate\n", "    extends: {file: external.yml, service: example}\n",
	} {
		raw := []byte("services:\n  app:\n    image: alpine:3.23\n" + extra)
		if _, _, err := parse("fixture", root, raw); err == nil {
			t.Fatalf("accepted unsafe configuration %s", extra)
		}
	}
	for _, prefix := range []string{"include: [external.yaml]\n", "secrets: {item: {file: /etc/passwd}}\n"} {
		if _, _, err := parse("fixture", root, []byte(prefix+"services:\n  app:\n    image: alpine:3.23\n")); err == nil {
			t.Fatalf("accepted %q", prefix)
		}
	}
}
