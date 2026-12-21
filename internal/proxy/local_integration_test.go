package proxy

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

func TestLocalCaddyEngine(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !strings.HasPrefix(socket, "/") {
		t.Skip("requires an isolated Linux daemon with preloaded Caddy 2.10 Alpine")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cli, err := client.New(client.WithHost("unix://" + socket))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	const label = "io.infralite.phase3-fixture"
	run := platform.RandomToken()[:12]
	tag := map[string]string{label: run}
	netw, err := cli.NetworkCreate(ctx, "caddy-test-"+run, client.NetworkCreateOptions{Driver: "bridge", Labels: tag})
	if err != nil {
		t.Fatal(err)
	}
	var owned []string
	var image string
	defer func() {
		clean, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		for _, id := range owned {
			info, err := cli.ContainerInspect(clean, id, client.ContainerInspectOptions{})
			if err == nil && info.Container.ID == id && info.Container.Config != nil && info.Container.Config.Labels[label] == run {
				if _, err = cli.ContainerRemove(clean, id, client.ContainerRemoveOptions{Force: true}); err != nil {
					t.Error(err)
				}
			}
		}
		view, err := cli.NetworkInspect(clean, netw.ID, client.NetworkInspectOptions{})
		if err == nil && view.Network.ID == netw.ID && view.Network.Labels[label] == run {
			if _, err = cli.NetworkRemove(clean, netw.ID, client.NetworkRemoveOptions{}); err != nil {
				t.Error(err)
			}
		}
		if image != "" {
			current, err := cli.ImageInspect(clean, image)
			if err == nil && current.ID == image && current.Config != nil && current.Config.Labels["io.infralite.phase3-image"] == run {
				if _, err = cli.ImageRemove(clean, image, client.ImageRemoveOptions{}); err != nil {
					t.Error(err)
				}
			}
		}
	}()
	launch := func(name string, cfg *container.Config, binds []mount.Mount) string {
		t.Helper()
		cfg.Labels = tag
		result, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Name: name, Config: cfg, HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode(netw.ID), Mounts: binds}})
		if err != nil {
			t.Fatal(err)
		}
		owned = append(owned, result.ID)
		if _, err = cli.ContainerStart(ctx, result.ID, client.ContainerStartOptions{}); err != nil {
			t.Fatal(err)
		}
		return result.ID
	}
	image = importHTTPFixture(t, ctx, cli, run)
	first := launch("old-"+run, &container.Config{Image: image, Env: []string{"FIXTURE_VERSION=old"}}, nil)
	second := launch("new-"+run, &container.Config{Image: image, Env: []string{"FIXTURE_VERSION=candidate"}}, nil)
	dir := t.TempDir()
	if err = os.Mkdir(filepath.Join(dir, "unmanaged"), 0755); err != nil {
		t.Fatal(err)
	}
	original := "# existing source remains byte-for-byte\n(shared) {\n\theader X-Test existing\n}\nimport unmanaged/*.caddy\nhttp://old.test, http://old-alias.test {\n\timport shared\n\treverse_proxy old-" + run + ":8080\n}\n"
	piece := "http://unrelated.test {\n\trespond \"unrelated\"\n}\n"
	writeFixture(t, dir, "Caddyfile", original)
	writeFixture(t, dir, "unmanaged/routes.caddy", piece)
	caddy := launch("caddy-"+run, &container.Config{Image: "caddy:2.10-alpine", Entrypoint: []string{"caddy"}, Cmd: []string{"run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"}}, []mount.Mount{{Type: mount.TypeBind, Source: dir, Target: "/etc/caddy", ReadOnly: true}})
	info, err := cli.ContainerInspect(ctx, caddy, client.ContainerInspectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	origin := ""
	for _, endpoint := range info.Container.NetworkSettings.Networks {
		if endpoint.NetworkID == netw.ID {
			origin = "http://" + endpoint.IPAddress.String()
		}
	}
	probe, err := NewHTTPProbe(origin, "", "")
	if err != nil {
		t.Fatal(err)
	}
	get := func(host, loc string) (string, http.Header, int, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", origin+loc, nil)
		if err != nil {
			return "", nil, 0, err
		}
		req.Host = host
		c := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := c.Do(req)
		if err != nil {
			return "", nil, 0, err
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, 4096))
		return string(data), res.Header, res.StatusCode, err
	}
	check := func(host, loc, want string) {
		t.Helper()
		body, headers, status, err := get(host, loc)
		if err != nil || status != 200 || body != want {
			t.Fatalf("%s%s: %d %q %v", host, loc, status, body, err)
		}
		if host == "published.test" && headers.Get("X-Fixture-Host") != host {
			t.Fatalf("candidate received Host %q", headers.Get("X-Fixture-Host"))
		}
	}
	for i := 0; i < 20; i++ {
		if _, err = probe.Probe(ctx, "old.test", "/", "", "http"); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	check("old.test", "/", "old")
	dataDir := t.TempDir()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "local", DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := New(engine.Caddy(caddy), dir, dir)
	s.Editor([]string{"old.test"}, nil)
	s.Mutations(db, nil, dataDir, probe)
	observation := s.inspect(ctx).view
	if observation.ReadOnly || !strings.HasPrefix(observation.Version, "v2.10.") || len(observation.Routes) != 2 {
		t.Fatalf("Caddy inspection: %+v", observation)
	}
	initial := Proposal{Action: "save", Route: Route{Domain: "new.test", Aliases: []string{"alias.new.test"}, ContainerID: first, Port: 8080, Enabled: true, TLS: "http", HeaderPolicy: "security", Compression: "gzip", Paths: []PathRule{{Prefix: "/base"}, {Prefix: "/base/private", ContainerID: second, Port: 8080, Strip: true}, {Prefix: "/jump", Redirect: "/base/item"}}}}
	plan, err := s.prepare(ctx, initial)
	if err != nil {
		t.Fatal(err)
	}
	if result := s.commit(ctx, plan, platform.RandomToken(), platform.Administrator); result.State != "succeeded" {
		t.Fatalf("real apply: %+v", result)
	}
	check("alias.new.test", "/", "old")
	check("new.test", "/base/item", "preserved")
	check("new.test", "/base/private/item", "stripped")
	if _, headers, status, _ := get("new.test", "/jump"); status != 308 || headers.Get("Location") != "/base/item" {
		t.Fatalf("redirect: %d %v", status, headers)
	}
	if _, headers, _, _ := get("new.test", "/"); headers.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("header policy missing")
	}
	check("unrelated.test", "/", "unrelated")
	initial.Route.ID = plan.route.ID
	initial.Route.ProbePath = "/intentionally-missing"
	next, err := s.prepare(ctx, initial)
	if err != nil {
		t.Fatal(err)
	}
	if result := s.commit(ctx, next, platform.RandomToken(), platform.Administrator); result.State != "failed" {
		t.Fatalf("probe failure: %+v", result)
	}
	if _, err := probe.Probe(ctx, "old.test", "/", "", "http"); err != nil {
		log, logErr := engine.Logs(ctx, caddy, docker.LogOptions{Tail: 30, Stream: "both"})
		if logErr == nil {
			data, _ := io.ReadAll(io.LimitReader(log.Body, 32768))
			log.Body.Close()
			t.Logf("disposable Caddy log: %q", data)
		}
		for _, fixtureID := range owned {
			current, _ := cli.ContainerInspect(ctx, fixtureID, client.ContainerInspectOptions{})
			t.Logf("fixture %s state %+v endpoint %+v", current.Container.Name, current.Container.State, current.Container.NetworkSettings)
		}
		t.Logf("Caddy adapter inspection: %+v", engine.Caddy(caddy))
	}
	check("old.test", "/", "old")
	check("new.test", "/base/private/item", "stripped")
	contents, err := os.ReadFile(filepath.Join(dir, "Caddyfile"))
	if err != nil || !strings.HasPrefix(string(contents), original) {
		t.Fatal("unrelated source changed", err)
	}
	contents, err = os.ReadFile(filepath.Join(dir, "unmanaged", "routes.caddy"))
	if err != nil || string(contents) != piece {
		t.Fatal("unmanaged import changed", err)
	}
	var rev string
	if err = db.QueryRow("SELECT id FROM proxy_revisions WHERE state='applied'").Scan(&rev); err != nil {
		t.Fatal(err)
	}
	result := s.Execute(ctx, platform.Job{ID: platform.RandomToken(), Actor: platform.Administrator, Operation: "proxy.restore", Payload: []byte(`{"revision":"` + rev + `"}`)})
	if result.State != "succeeded" {
		t.Fatal(result)
	}
	if now, _ := os.ReadFile(filepath.Join(dir, "Caddyfile")); string(now) != original {
		t.Fatal("restore did not preserve exact source")
	}
	check("old-alias.test", "/", "old")
	if slices.Contains(s.inspect(ctx).view.AdaptedHosts, "new.test") {
		t.Fatal("restored config still matches removed host")
	}
	runIntegrated(t, ctx, engine, db, s, image, netw.ID, run, check)
}
