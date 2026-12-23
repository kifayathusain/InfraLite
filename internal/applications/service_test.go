package applications

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/registry"
)

type fixtureEngine struct {
	*docker.Demo
	addr     string
	created  int
	hostPort int
}

func (e *fixtureEngine) CreateWorkload(ctx context.Context, in docker.Workload) (string, error) {
	e.created++
	e.hostPort = in.HostPort
	return e.Demo.CreateWorkload(ctx, in)
}
func (e *fixtureEngine) ProbeWorkload(ctx context.Context, id docker.WorkloadIdentity, network string, port int, path string) error {
	if err := e.Demo.ProbeWorkload(ctx, id, network, port, "/health"); err != nil {
		return err
	}
	host, p, _ := net.SplitHostPort(e.addr)
	n, _ := strconv.Atoi(p)
	return docker.ProbeHTTP(ctx, host, n, path)
}
func TestDeployFixtureAndFailureIsolation(t *testing.T) {
	ctx := context.Background()
	httpFixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(204)
		} else {
			w.WriteHeader(503)
		}
	}))
	defer httpFixture.Close()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	registries, err := registry.New(db, platform.NewSecrets(""), nil, registry.DemoProbe{})
	if err != nil {
		t.Fatal(err)
	}
	engine := &fixtureEngine{Demo: docker.NewDemo(), addr: httpFixture.Listener.Addr().String()}
	before, err := engine.Containers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	jobs := platform.NewJobs(db, nil, func(error) {})
	images := registry.NewImages(registries, engine, registry.DemoProbe{}, db, jobs)
	s := New(db, engine, images, jobs)
	now := int64(1)
	for _, tc := range []struct{ name, path, state string }{{"healthy", "/health", "succeeded"}, {"broken", "/bad", "failed"}} {
		id := platform.RandomToken()
		raw := `{"image":"alpine:3","pullPolicy":"always","networkId":"` + strings.Repeat("b", 64) + `","internalPort":8080,"restartPolicy":"no","health":{"path":"` + tc.path + `","timeoutSeconds":1}}`
		if _, err = db.Exec("INSERT INTO apps(id,name,revision,config,created_at) VALUES(?,?,1,?,?)", id, tc.name, raw, now); err != nil {
			t.Fatal(err)
		}
		input := deployInput{Revision: 1}
		job, err := jobs.Submit(ctx, platform.Administrator, "app.deploy", "app:"+id, "fixture", id, input)
		if err != nil {
			job, err = jobs.Submit(ctx, platform.Administrator, "app.deploy", "app:"+id, "fixture-"+tc.name, id, input)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err = jobs.Submit(ctx, platform.Administrator, "app.deploy", "app:"+id, "different", id, input); err != platform.ErrJobConflict {
			t.Fatalf("duplicate target: %v", err)
		}
		job.Payload = []byte(`{"expectedRevision":1}`)
		out := s.Execute(ctx, job)
		if out.State != tc.state {
			t.Fatalf("deployment %s: %+v", tc.name, out)
		}
	}
	if engine.created != 2 || engine.hostPort != 0 {
		t.Fatalf("created %d, host port %d", engine.created, engine.hostPort)
	}
	containers, err := engine.Containers(ctx)
	if err != nil || len(containers) != len(before)+1 {
		t.Fatalf("only a single workload should remain: %+v %v", containers, err)
	}
	found := false
	for _, item := range containers {
		if item.Name == "external-sentinel" && item.State == "running" {
			found = true
		}
	}
	if !found {
		t.Fatal("fixture sentinel changed")
	}
}
