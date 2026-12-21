package applications

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/registry"
)

func TestUpgradeRecoversOldEndpointAndRollback(t *testing.T) {
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/ready" {
			w.WriteHeader(200)
		} else {
			w.WriteHeader(503)
		}
	}))
	defer server.Close()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts, err := registry.New(db, platform.NewSecrets(""), nil, registry.DemoProbe{})
	if err != nil {
		t.Fatal(err)
	}
	engine := &fixtureEngine{Demo: docker.NewDemo(), addr: server.Listener.Addr().String()}
	jobs := platform.NewJobs(db, nil, func(error) {})
	s := New(db, engine, registry.NewImages(accounts, engine, registry.DemoProbe{}, db, jobs), jobs)
	id := platform.RandomToken()
	cfg := Config{Image: "alpine:1", NetworkID: strings.Repeat("b", 64), Port: 8080, PullPolicy: "always", Restart: "always", Health: Health{Path: "/ready", Timeout: 1}, Mounts: []Storage{{Type: "volume", Source: "demo-data", Target: "/fixture", ReadOnly: true}}}
	save := func(revision int) {
		t.Helper()
		raw, _ := json.Marshal(cfg)
		if _, err := db.Exec("INSERT INTO apps(id,name,revision,config,created_at) VALUES(?,'upgrade',?,?,1) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,config=excluded.config", id, revision, raw); err != nil {
			t.Fatal(err)
		}
	}
	queue := func(in deployInput, want string) {
		t.Helper()
		raw, _ := json.Marshal(in)
		job, err := jobs.Submit(ctx, platform.Administrator, "app.deploy", "app:"+id, platform.RandomToken(), id, in)
		if err != nil {
			t.Fatal(err)
		}
		job.Payload = raw
		outcome := s.Execute(ctx, job)
		if outcome.State != want {
			t.Fatalf("job expected %s: %+v", want, outcome)
		}
		if _, err = db.Exec("UPDATE jobs SET state=? WHERE id=?", outcome.State, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	save(1)
	queue(deployInput{Revision: 1}, "succeeded")
	old, err := s.app(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	oldDeploy, err := s.deployRecord(ctx, old.Active)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Image = "alpine:2"
	cfg.Health.Path = "/bad"
	save(2)
	queue(deployInput{Revision: 2, Mode: "upgrade"}, "failed")
	after, err := s.app(ctx, id)
	if err != nil || after.Active != old.Active {
		t.Fatal("bad candidate displaced previous workload", err)
	}
	if err = engine.ProbeWorkload(ctx, identity(oldDeploy), cfg.NetworkID, 8080, "/ready"); err != nil {
		t.Fatal("previous HTTP endpoint failed", err)
	}
	cfg.Health.Path = "/ready"
	save(3)
	queue(deployInput{Revision: 3, Mode: "upgrade"}, "succeeded")
	active, err := s.app(ctx, id)
	if err != nil || active.Active == old.Active {
		t.Fatal("healthy upgrade did not activate", err)
	}
	queue(deployInput{Revision: 3, Mode: "rollback", SourceID: old.Active}, "succeeded")
	rolled, err := s.app(ctx, id)
	if err != nil || rolled.Config.Image != "alpine:1" || rolled.Revision != 4 {
		t.Fatalf("rollback config mismatch %+v %v", rolled, err)
	}
	d, err := s.deployRecord(ctx, rolled.Active)
	if err != nil || d.Digest != oldDeploy.Digest {
		t.Fatal("rollback did not use recorded digest", err)
	}
}
