package applications

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestDotenvIsLiteralAndRejectsDuplicates(t *testing.T) {
	values, err := ParseEnv("A=\"${HOME}\"\r\n# comment\r\nB=$(touch forbidden)\r\n")
	if err != nil || len(values) != 2 || values[0].Value != "${HOME}" || values[1].Value != "$(touch forbidden)" {
		t.Fatalf("literal parsing: %v %v", values, err)
	}
	for _, v := range []string{"A=1\nA=2", "=bad", "ABC", "export X=1"} {
		if _, err = ParseEnv(v); err == nil {
			t.Fatalf("accepted %q", v)
		}
	}
}
func TestStorageAndSecretReferences(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := platform.OpenState(ctx, platform.Config{DataDir: dir, Mode: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	root := filepath.Join(dir, "approved")
	outside := filepath.Join(dir, "outside")
	for _, p := range []string{root, outside} {
		if err = os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	key := filepath.Join(dir, "key")
	if err = platform.InitKey(key); err != nil {
		t.Fatal(err)
	}
	demo := docker.NewDemo()
	s := New(db, demo, nil, nil)
	if err = s.ConfigureStorage(platform.NewSecrets(key), []string{root}); err != nil {
		t.Fatal(err)
	}
	a := App{ID: platform.RandomToken(), Name: "fixture", Revision: 1, Config: Config{Image: "alpine", NetworkID: strings.Repeat("b", 64), Port: 8080, PullPolicy: "always", Restart: "no"}}
	raw, _ := json.Marshal(a.Config)
	if _, err = db.Exec("INSERT INTO apps(id,name,revision,config,created_at) VALUES(?,?,1,?,1)", a.ID, a.Name, raw); err != nil {
		t.Fatal(err)
	}
	mux := chi.NewRouter()
	s.Register(mux)
	request := httptest.NewRequest("POST", "/apps/"+a.ID+"/secrets", strings.NewReader(`{"name":"TOKEN","value":"fixture-private-material"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, request)
	if response.Code != 201 || strings.Contains(response.Body.String(), "fixture-private-material") {
		t.Fatalf("secret response: %d", response.Code)
	}
	var secret SecretView
	if err = json.Unmarshal(response.Body.Bytes(), &secret); err != nil {
		t.Fatal(err)
	}
	in := a.Config
	in.Variables = []Variable{{Name: "TOKEN", SecretID: secret.ID}}
	if vars, _, err := s.workloadSettings(ctx, a, in, true); err != nil || len(vars) != 1 || vars[0] != "TOKEN=fixture-private-material" {
		t.Fatal("secret materialization failed", err)
	}
	if _, _, err := s.workloadSettings(ctx, App{ID: platform.RandomToken()}, in, false); err == nil {
		t.Fatal("cross-app secret accepted")
	}
	for _, mount := range []Storage{
		{Type: "bind", Source: outside, Target: "/data", ReadOnly: true},
		{Type: "bind", Source: root, Target: "/data"},
		{Type: "volume", Source: "demo-data", Target: "/var/run/docker.sock"},
	} {
		in.Mounts = []Storage{mount}
		if _, _, err := s.workloadSettings(ctx, a, in, false); err == nil {
			t.Fatalf("unsafe mount accepted %+v", mount)
		}
	}
	in.Mounts = []Storage{{Type: "bind", Source: root, Target: "/fixture", ReadOnly: true}}
	if _, _, err = s.workloadSettings(ctx, a, in, false); err != nil {
		t.Fatal("approved bind rejected", err)
	}
	t.Run("symlink escape", func(t *testing.T) {
		link := filepath.Join(root, "escape")
		if err := os.Symlink(outside, link); err != nil {
			t.Skip("symlink creation unavailable on this host")
		}
		if _, err := s.source(link); err == nil {
			t.Fatal("symlink escape accepted")
		}
	})
	for _, port := range []int{-1, 0, 65536} {
		in.Port = port
		if err = s.validate(ctx, in); err == nil {
			t.Fatalf("invalid port accepted %d", port)
		}
	}
}
