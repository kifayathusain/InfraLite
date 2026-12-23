package proxy

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/docker"
)

type fixture struct {
	dir    string
	target docker.CaddyTarget
}

func (f *fixture) Inspect(context.Context) (docker.CaddyTarget, error)         { return f.target, nil }
func (f *fixture) Version(context.Context, docker.CaddyTarget) (string, error) { return "v2.10.2", nil }
func (f *fixture) Read(_ context.Context, t docker.CaddyTarget, p string) ([]byte, error) {
	if t.FileBind {
		return os.ReadFile(filepath.Join(f.dir, "Caddyfile"))
	}
	return os.ReadFile(filepath.Join(f.dir, filepath.FromSlash(strings.TrimPrefix(p, t.MountDestination+"/"))))
}
func (f *fixture) Adapt(context.Context, docker.CaddyTarget, string) ([]byte, error) {
	return []byte(`{"apps":{"http":{"servers":{"server":{"routes":[{"match":[{"host":["one.test","alias.test"]}]}]}}}}}`), nil
}
func (f *fixture) Live(ctx context.Context, t docker.CaddyTarget) ([]byte, error) {
	return f.Adapt(ctx, t, t.Config)
}
func (f *fixture) Logs(context.Context, docker.CaddyTarget) ([]map[string]string, error) {
	return nil, nil
}
func (f *fixture) Upstream(_ context.Context, _ docker.CaddyTarget, id string) (string, error) {
	if id == strings.Repeat("b", 64) {
		return "fixture-app", nil
	}
	return "", ErrInvalid
}
func makeFixture(t *testing.T) (*Service, *fixture) {
	t.Helper()
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "external"), 0700)
	writeFixture(t, dir, "Caddyfile", "# Comments stay byte-for-byte\r\n(shared) {\r\n\theader X-Secret \"sensitive-value\"\r\n}\r\n\r\nimport external/*.caddy\r\n\r\nhttp://one.test, http://alias.test {\r\n\treverse_proxy fixture-app:8080\r\n}\r\n")
	writeFixture(t, dir, "external/old.caddy", "http://old.test {\n\timport shared\n\trespond \"old body\"\n}\n")
	runtime := &fixture{dir: dir, target: docker.CaddyTarget{ID: strings.Repeat("a", 64), Name: "caddy", Explicit: true, Config: "/etc/caddy/Caddyfile", MountDestination: "/etc/caddy", MountSource: filepath.ToSlash(dir)}}
	return New(runtime, dir, filepath.ToSlash(dir)), runtime
}
func writeFixture(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestInspectPreservesSourceAndDetectsReadOnlyLayouts(t *testing.T) {
	service, f := makeFixture(t)
	file := filepath.Join(f.dir, "Caddyfile")
	before, _ := os.ReadFile(file)
	view := service.inspect(context.Background()).view
	if view.ReadOnly || len(view.Routes) != 2 || len(view.Imports) != 1 || len(view.AdaptedHosts) != 2 {
		t.Fatalf("inspection %+v", view)
	}
	if strings.Contains(view.Sources["Caddyfile"], "sensitive-value") {
		t.Fatal("source exposed a header secret")
	}
	after, _ := os.ReadFile(file)
	if string(before) != string(after) {
		t.Fatal("inspection rewrote source")
	}
	f.target.FileBind = true
	if v := service.inspect(t.Context()).view; len(v.Routes) != 1 || v.Routes[0].Upstream != "fixture-app:8080" || v.Routes[0].Extractable {
		t.Fatal(v)
	}
	f.target.MountDestination = f.target.Config
	if v := service.inspect(context.Background()).view; !v.ReadOnly || !strings.Contains(strings.Join(v.Diagnostics, " "), "single-file") {
		t.Fatal(v)
	}
	f.target.FileBind = false
	f.target.MountDestination = ""
	if v := service.inspect(context.Background()).view; !v.ReadOnly || !strings.Contains(strings.Join(v.Diagnostics, " "), "mount") {
		t.Fatal(v)
	}
	f.target.MountDestination = path.Dir(f.target.Config)
	writeFixture(t, f.dir, "external/Caddyfile", "http://nested.test {\n\trespond \"nested\"\n}\n")
	f.target.Config = "/etc/caddy/external/Caddyfile"
	if v := service.inspect(context.Background()).view; !v.ReadOnly || len(v.Routes) != 1 {
		t.Fatal("nested work directory should remain inspectable and read-only", v)
	}
	f.target.Config = "/etc/caddy/Caddyfile"
	writeFixture(t, f.dir, "Caddyfile", "import sites-enabled/*.caddy\nimport sites-enabled/*.caddy\n")
	if v := service.inspect(context.Background()).view; !v.ReadOnly {
		t.Fatal("repeated managed import allowed")
	}
	writeFixture(t, f.dir, "Caddyfile", "import /outside/*.caddy\n")
	if v := service.inspect(context.Background()).view; !v.ReadOnly {
		t.Fatal("unsafe import allowed")
	}
	f.target.APIOnly = true
	if v := service.inspect(context.Background()).view; !v.ReadOnly || len(v.AdaptedHosts) != 2 {
		t.Fatal(v)
	}
}

func TestPrivateInspection(t *testing.T) {
	s, f := makeFixture(t)
	f.target.APIOnly = true
	v := s.inspect(context.Background()).view
	if !v.LiveReadable || !v.ReadOnly || v.ApplyConfigured || len(v.AdaptedHosts) != 2 {
		t.Fatal(v)
	}
}
