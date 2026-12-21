package proxy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPreviewRouteAndExtractWithoutWrites(t *testing.T) {
	ctx := context.Background()
	service, f := makeFixture(t)
	service.Editor([]string{"manager.test"}, []string{"fixture-app:8080"})
	file := filepath.Join(f.dir, "Caddyfile")
	old, _ := os.ReadFile(file)
	in := Proposal{Action: "save", Route: Route{Domain: "new.test", Aliases: []string{"new-alias.test"}, Enabled: true, ContainerID: strings.Repeat("b", 64), Port: 8080, TLS: "http"}}
	p, err := service.prepare(ctx, in)
	if err != nil || len(p.edits) != 2 || strings.Count(string(p.after["Caddyfile"]), "import sites-enabled/*.caddy") != 1 {
		t.Fatalf("preview %+v %v", p.edits, err)
	}
	if next, _ := os.ReadFile(file); string(next) != string(old) {
		t.Fatal("preview wrote Caddyfile")
	}
	if !strings.HasPrefix(string(p.after["Caddyfile"]), string(old)) {
		t.Fatal("preview altered unrelated bytes")
	}
	extract, err := service.prepare(ctx, Proposal{Action: "extract", Existing: "http://one.test"})
	if err != nil {
		t.Fatal(err)
	}
	caddyfile := string(extract.after["Caddyfile"])
	if !strings.Contains(caddyfile, "# Comments stay byte-for-byte\r\n") || !strings.Contains(caddyfile, "import external/*.caddy\r\n") || strings.Contains(caddyfile, "reverse_proxy fixture-app") || extract.route.TLS != "http" || len(extract.route.Aliases) != 1 {
		t.Fatal("extraction drifted")
	}
	if _, err = service.prepare(ctx, Proposal{Action: "extract", Existing: "http://old.test"}); !errors.Is(err, ErrUnsafe) {
		t.Fatalf("complex block accepted: %v", err)
	}
	for _, name := range []string{"one.test", "manager.test", "bad\nsite"} {
		bad := in
		bad.Route.Domain = name
		if _, err = service.prepare(ctx, bad); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	in.Route.ContainerID = strings.Repeat("c", 64)
	if _, err = service.prepare(ctx, in); !errors.Is(err, ErrInvalid) {
		t.Fatal("unreachable network accepted", err)
	}
}
