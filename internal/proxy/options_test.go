package proxy

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestRouteOptionsOrderStripAndRedirectValidation(t *testing.T) {
	s, _ := makeFixture(t)
	s.Editor(nil, []string{"fixture-app:8080", "second:8081"})
	in := Proposal{Action: "save", Route: Route{Domain: "paths.test", Enabled: true, Upstream: "fixture-app", Port: 8080, Compression: "both", HeaderPolicy: "security", Paths: []PathRule{{Prefix: "/api"}, {Prefix: "/api/private", Strip: true, Upstream: "second", Port: 8081}}}}
	p, err := s.prepare(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	source := string(p.after[routePath(p.route.ID)])
	for _, part := range []string{"encode zstd gzip", "X-Content-Type-Options nosniff", "@infra0 path /api/private /api/private/*", "uri strip_prefix /api/private", "reverse_proxy second:8081", "paths.test {"} {
		if !strings.Contains(source, part) {
			t.Fatalf("missing %q", part)
		}
	}
	if strings.Count(source, "strip_prefix") != 1 {
		t.Fatal("fallback changed the path prefix")
	}
	in.Route.Paths = []PathRule{{Prefix: "/one", Redirect: "/two"}, {Prefix: "/two", Redirect: "http://paths.test/one"}}
	if _, err = s.prepare(context.Background(), in); !errors.Is(err, ErrInvalid) {
		t.Fatal("redirect loop was accepted", err)
	}
	in.Route.Paths = []PathRule{{Prefix: "/one", Redirect: "/two\nrespond injected"}}
	if _, err = s.prepare(context.Background(), in); !errors.Is(err, ErrInvalid) {
		t.Fatal("control accepted", err)
	}
	in.Route.Paths = []PathRule{{Prefix: "/one", Redirect: "/two"}}
	in.Route.Aliases = []string{"paths-alias.test"}
	in.Route.TLS = "internal"
	if p, err = s.prepare(context.Background(), in); err != nil || !strings.Contains(string(p.after[routePath(p.route.ID)]), "tls internal") {
		t.Fatal("internal CA configuration missing", err)
	}
}
