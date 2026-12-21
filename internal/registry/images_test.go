package registry

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

type stoppedPull struct{ *docker.Demo }

func (stoppedPull) PullPinned(context.Context, string, string, string, string, oci.Platform) (string, error) {
	return "", docker.ErrUnavailable
}
func TestImageResolutionPoliciesAndChange(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts, err := New(db, platform.NewSecrets(""), nil, DemoProbe{})
	if err != nil {
		t.Fatal(err)
	}
	fake := docker.NewDemo()
	images := NewImages(accounts, fake, DemoProbe{}, db, nil)
	first, err := images.Resolve(ctx, ImageRequest{Reference: "alpine:1", Policy: "always"})
	if err != nil || !strings.Contains(first.Pinned, "@sha256:") {
		t.Fatalf("pin: %+v %v", first, err)
	}
	if _, err = images.Resolve(ctx, ImageRequest{Reference: "alpine:2", Policy: "always", ExpectedDigest: first.Digest}); !errors.Is(err, ErrConflict) {
		t.Fatal("changed digest", err)
	}
	if _, err = images.Resolve(ctx, ImageRequest{Reference: "alpine:1", Policy: "never"}); !errors.Is(err, ErrMissing) {
		t.Fatal("local-only fetched", err)
	}
	for tag, want := range map[string]error{"missing": ErrMissing, "throttled": ErrThrottled} {
		if _, err = images.Resolve(ctx, ImageRequest{Reference: "alpine:" + tag, Policy: "always"}); !errors.Is(err, want) {
			t.Fatalf("%s: %v", tag, err)
		}
	}
	id, err := images.Materialize(ctx, ImageRequest{}, first)
	if err != nil || id == "" {
		t.Fatal("materialize", err)
	}
	image, err := images.Resolve(ctx, ImageRequest{Reference: id, Policy: "never"})
	if err != nil || image.Source != "local" {
		t.Fatalf("local: %+v %v", image, err)
	}
	failed := NewImages(accounts, stoppedPull{fake}, DemoProbe{}, db, platform.NewJobs(db, nil, func(error) {}))
	outcome := failed.Execute(ctx, platform.Job{Payload: []byte(`{"reference":"alpine:1","pullPolicy":"always"}`)})
	if outcome.State != "needs_review" {
		t.Fatalf("interrupted pull: %+v", outcome)
	}
}
func TestManifestAuthIsScopedAndPlatformSelected(t *testing.T) {
	pin := "sha256:" + strings.Repeat("a", 64)
	document := `{"schemaVersion":2,"manifests":[{"digest":"` + pin + `","platform":{"os":"linux","architecture":"amd64"}}]}`
	calls := 0
	d := NewDistribution(testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Host != "ghcr.io" {
			t.Fatal("unexpected request host")
		}
		if r.URL.Path == "/token" {
			if r.URL.Query().Get("scope") != "repository:example/site:pull" {
				t.Fatal("wrong scope")
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"token":"vetted-fixture"}`))}, nil
		}
		if r.Header.Get("Authorization") == "Bearer vetted-fixture" {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(document))}, nil
		}
		return &http.Response{StatusCode: 401, Header: http.Header{"Www-Authenticate": {`Bearer realm="https://ghcr.io/token",service="ghcr.io",scope="repository:other:push"`}}, Body: io.NopCloser(strings.NewReader(""))}, nil
	}))
	ctx := context.Background()
	result, err := d.Manifest(ctx, "ghcr.io", "example/site", "latest", Credential{Username: "fixture", Password: "token"}, oci.Platform{OS: "linux", Architecture: "amd64"})
	if err != nil || result != pin || calls != 3 {
		t.Fatalf("manifest: %v calls=%d", err, calls)
	}
	if _, err = d.Manifest(ctx, "ghcr.io", "example/site", "latest", Credential{}, oci.Platform{OS: "linux", Architecture: "arm64"}); !errors.Is(err, ErrPlatform) {
		t.Fatal("wrong architecture accepted", err)
	}
}
