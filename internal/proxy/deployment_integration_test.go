package proxy

import (
	"archive/tar"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/applications"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/registry"
	"github.com/moby/moby/client"
)

func TestHTTPFixtureProcess(t *testing.T) {
	if os.Getenv("INFRALITE_PHASE3_PROCESS") != "1" {
		t.Skip("only runs in the test-owned HTTP workload")
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := os.Getenv("FIXTURE_VERSION")
		w.Header().Set("X-Fixture-Host", r.Host)
		switch {
		case r.URL.Path == "/":
			fmt.Fprint(w, version)
		case version == "old" && r.URL.Path == "/base/item":
			fmt.Fprint(w, "preserved")
		case version == "candidate" && r.URL.Path == "/item":
			fmt.Fprint(w, "stripped")
		default:
			http.NotFound(w, r)
		}
	})
	server := http.Server{Addr: ":8080", ReadHeaderTimeout: 2 * time.Second, Handler: handler}
	t.Fatal(server.ListenAndServe())
}
func importHTTPFixture(t *testing.T, ctx context.Context, cli *client.Client, run string) string {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		archive := tar.NewWriter(writer)
		err := archive.WriteHeader(&tar.Header{Name: "fixture", Mode: 0755, Size: info.Size()})
		if err == nil {
			_, err = io.Copy(archive, f)
		}
		finishErr := archive.Close()
		if err == nil {
			err = finishErr
		}
		_ = writer.CloseWithError(err)
	}()
	result, err := cli.ImageImport(ctx, client.ImageImportSource{SourceName: "-", Source: reader}, "", client.ImageImportOptions{Changes: []string{
		"LABEL io.infralite.phase3-image=" + run, "ENV INFRALITE_PHASE3_PROCESS=1", `ENTRYPOINT ["/fixture","-test.run=^TestHTTPFixtureProcess$"]`,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	var out struct{ Status string }
	if err = json.NewDecoder(result).Decode(&out); err != nil || out.Status == "" {
		t.Fatalf("fixture image import: %v", err)
	}
	return out.Status
}
func runIntegrated(t *testing.T, ctx context.Context, engine *docker.Engine, db *sql.DB, proxy *Service, image, network, run string, check func(string, string, string)) {
	t.Helper()
	appID := platform.RandomToken()
	defer func() {
		cleanup, end := context.WithTimeout(context.Background(), 45*time.Second)
		defer end()
		rows, err := db.QueryContext(cleanup, "SELECT id,container_id FROM deployments WHERE app_id=? AND container_id<>''", appID)
		if err != nil {
			t.Error(err)
			return
		}
		var ids []docker.WorkloadIdentity
		for rows.Next() {
			id := docker.WorkloadIdentity{AppID: appID}
			if err = rows.Scan(&id.DeploymentID, &id.ContainerID); err == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			_ = engine.ChangeWorkload(cleanup, id, "stop")
			if err = engine.ChangeWorkload(cleanup, id, "remove"); err != nil && err != docker.ErrMissing {
				t.Error(err)
			}
		}
	}()
	registries, err := registry.New(db, platform.NewSecrets(""), nil, registry.DemoProbe{})
	if err != nil {
		t.Fatal(err)
	}
	jobs := platform.NewJobs(db, nil, func(error) {})
	svc := applications.New(db, engine, registry.NewImages(registries, engine, registry.DemoProbe{}, db, jobs), jobs)
	svc.Proxy(proxy)
	settings := applications.Config{Image: image, PullPolicy: "never", NetworkID: network, Port: 8080, Restart: "no", Health: applications.Health{Path: "/", Timeout: 4}, Domains: &applications.Domains{Domain: "published.test", TLS: "http"}}
	deploy := func(version string, revision int, want string) {
		t.Helper()
		settings.Variables = []applications.Variable{{Name: "FIXTURE_VERSION", Value: version}}
		raw, _ := json.Marshal(settings)
		_, err := db.Exec("INSERT INTO apps(id,name,revision,config,created_at) VALUES(?, ?,?,?,1) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,config=excluded.config", appID, "published-"+run, revision, raw)
		if err != nil {
			t.Fatal(err)
		}
		input := map[string]any{"expectedRevision": revision}
		job, err := jobs.Submit(ctx, platform.Administrator, "app.deploy", "app:"+appID, platform.RandomToken(), appID, input)
		if err != nil {
			t.Fatal(err)
		}
		job.Payload, _ = json.Marshal(input)
		result := svc.Execute(ctx, job)
		if result.State != want {
			t.Fatalf("integrated deployment %s: %+v", version, result)
		}
		if _, err = db.Exec("UPDATE jobs SET state=? WHERE id=?", result.State, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	deploy("first", 1, "succeeded")
	check("published.test", "/", "first")
	var dns, cert string
	if err := db.QueryRow("SELECT dns_status, certificate_status FROM deployments WHERE app_id=? AND state='active'", appID).Scan(&dns, &cert); err != nil || dns != "unverified" || cert != "unknown" {
		t.Fatalf("publication observation: DNS %q, certificate %q, error %v", dns, cert, err)
	}
	deploy("second", 2, "succeeded")
	check("published.test", "/", "second")
	ordinary := proxy.mutate.prober
	called := false
	proxy.mutate.prober = probeFunc(func(h, p, r, tlsMode string) (bool, error) {
		if h == "published.test" && !called {
			called = true
			return false, ErrUnavailable
		}
		return ordinary.Probe(ctx, h, p, r, tlsMode)
	})
	deploy("failed", 3, "failed")
	proxy.mutate.prober = ordinary
	if !called {
		t.Fatal("proxy failure was not reached")
	}
	check("published.test", "/", "second")
}
