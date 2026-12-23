package applications

import (
	"archive/tar"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/registry"
	"github.com/moby/moby/client"
)

func TestApplicationFixtureProcess(t *testing.T) {
	if os.Getenv("INFRALITE_FIXTURE_PROCESS") != "1" {
		t.Skip("runs only inside the test-owned workload")
	}
	if os.Getenv("STATELESS") == "yes" {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/ready" || os.Getenv("FAIL_READY") == "yes" {
				w.WriteHeader(503)
				return
			}
			_, _ = fmt.Fprintf(w, "%s:saved-marker", os.Getenv("VERSION"))
		})
		t.Fatal((&http.Server{Addr: ":8080", Handler: handler, ReadHeaderTimeout: 2 * time.Second}).ListenAndServe())
	}
	marker, err := os.OpenFile("/state/marker", os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err == nil {
		_, err = marker.WriteString("saved-marker")
		marker.Close()
	}
	if err != nil && !os.IsExist(err) {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ready" || os.Getenv("FAIL_READY") == "yes" {
			w.WriteHeader(503)
			return
		}
		data, err := os.ReadFile("/state/marker")
		if err != nil {
			w.WriteHeader(500)
			return
		}
		_, _ = fmt.Fprintf(w, "%s:%s", os.Getenv("VERSION"), data)
	})
	t.Fatal((&http.Server{Addr: ":8080", Handler: handler, ReadHeaderTimeout: 2 * time.Second}).ListenAndServe())
}
func TestLocalApplicationEngine(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !strings.HasPrefix(socket, "/") {
		t.Skip("requires an isolated Linux daemon in the same network namespace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	engine.SetProbeImage(os.Getenv("INFRALITE_TEST_PROBE_IMAGE"))
	cli, err := client.New(client.WithHost("unix://" + socket))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	run := platform.RandomToken()[:12]
	const label = "io.infralite.phase2-fixture"
	labels := map[string]string{label: run}
	n, err := cli.NetworkCreate(ctx, "infralite-"+run, client.NetworkCreateOptions{Driver: "bridge", Labels: labels})
	if err != nil {
		t.Fatal(err)
	}
	volume, err := cli.VolumeCreate(ctx, client.VolumeCreateOptions{Name: "fixture-" + run, Driver: "local", Labels: labels})
	if err != nil {
		t.Fatal(err)
	}
	image := ""
	var created []docker.WorkloadIdentity
	defer func() {
		cleanup, release := context.WithTimeout(context.Background(), 40*time.Second)
		defer release()
		for _, ident := range created {
			if err := engine.ChangeWorkload(cleanup, ident, "stop"); err != nil && !errorsMissing(err) {
				t.Error(err)
			}
			if err := engine.ChangeWorkload(cleanup, ident, "remove"); err != nil && !errorsMissing(err) {
				t.Error(err)
			}
		}
		if current, err := cli.VolumeInspect(cleanup, volume.Volume.Name, client.VolumeInspectOptions{}); err == nil && current.Volume.Name == volume.Volume.Name && current.Volume.Labels[label] == run {
			if _, err = cli.VolumeRemove(cleanup, volume.Volume.Name, client.VolumeRemoveOptions{}); err != nil {
				t.Error(err)
			}
		}
		if current, err := cli.NetworkInspect(cleanup, n.ID, client.NetworkInspectOptions{}); err == nil && current.Network.ID == n.ID && current.Network.Labels[label] == run {
			if _, err = cli.NetworkRemove(cleanup, n.ID, client.NetworkRemoveOptions{}); err != nil {
				t.Error(err)
			}
		}
		if current, err := cli.ImageInspect(cleanup, image); image != "" && err == nil && current.ID == image && current.Config != nil && current.Config.Labels[label] == run {
			if _, err = cli.ImageRemove(cleanup, image, client.ImageRemoveOptions{}); err != nil {
				t.Error(err)
			}
		}
	}()
	file, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer binary.Close()
	info, err := binary.Stat()
	if err != nil {
		t.Fatal(err)
	}
	reader, writer := io.Pipe()
	defer reader.Close()
	go func() {
		archive := tar.NewWriter(writer)
		var writeErr error
		if writeErr = archive.WriteHeader(&tar.Header{Name: "fixture", Mode: 0755, Size: info.Size()}); writeErr == nil {
			_, writeErr = io.Copy(archive, binary)
		}
		closeErr := archive.Close()
		if writeErr == nil {
			writeErr = closeErr
		}
		_ = writer.CloseWithError(writeErr)
	}()
	stream, err := cli.ImageImport(ctx, client.ImageImportSource{Source: reader, SourceName: "-"}, "", client.ImageImportOptions{
		Changes: []string{"LABEL " + label + "=" + run, "ENV INFRALITE_FIXTURE_PROCESS=1", `ENTRYPOINT ["/fixture","-test.run=^TestApplicationFixtureProcess$"]`},
	})
	if err != nil {
		t.Fatal(err)
	}
	var imported struct {
		Status string
		Error  string
	}
	err = json.NewDecoder(stream).Decode(&imported)
	stream.Close()
	image = strings.TrimSpace(imported.Status)
	if err != nil || !strings.HasPrefix(image, "sha256:") {
		t.Fatalf("fixture image import failed: %s %v", imported.Error, err)
	}
	db, err := platform.OpenState(ctx, platform.Config{Mode: "local", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	accounts, err := registry.New(db, platform.NewSecrets(""), nil, registry.DemoProbe{})
	if err != nil {
		t.Fatal(err)
	}
	jobs := platform.NewJobs(db, nil, func(error) {})
	s := New(db, engine, registry.NewImages(accounts, engine, registry.DemoProbe{}, db, jobs), jobs)
	id := platform.RandomToken()
	cfg := Config{Image: image, NetworkID: n.ID, Port: 8080, PullPolicy: "never", Restart: "unless-stopped", Health: Health{Path: "/ready", Timeout: 3}, Mounts: []Storage{{Source: volume.Volume.Name, Type: "volume", Target: "/state"}}, Variables: []Variable{{Name: "VERSION", Value: "first"}}}
	save := func(revision int) {
		t.Helper()
		data, _ := json.Marshal(cfg)
		_, err := db.Exec("INSERT INTO apps(id,name,revision,config,created_at) VALUES(?, ?,?,?,1) ON CONFLICT(id) DO UPDATE SET revision=excluded.revision,config=excluded.config", id, "phase2-"+run, revision, data)
		if err != nil {
			t.Fatal(err)
		}
	}
	remember := func() {
		t.Helper()
		rows, err := db.Query("SELECT id,container_id FROM deployments WHERE app_id=? AND container_id<>''", id)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		created = nil
		for rows.Next() {
			item := docker.WorkloadIdentity{AppID: id}
			if err := rows.Scan(&item.DeploymentID, &item.ContainerID); err != nil {
				t.Fatal(err)
			}
			created = append(created, item)
		}
	}
	queue := func(in deployInput, want string) {
		t.Helper()
		job, err := jobs.Submit(ctx, platform.Administrator, "app.deploy", "app:"+id, platform.RandomToken(), id, in)
		if err != nil {
			t.Fatal(err)
		}
		job.Payload, _ = json.Marshal(in)
		out := s.Execute(ctx, job)
		remember()
		if out.State != want {
			t.Fatalf("local deploy wanted %s: %+v", want, out)
		}
		if _, err = db.Exec("UPDATE jobs SET state=? WHERE id=?", out.State, job.ID); err != nil {
			t.Fatal(err)
		}
	}
	check := func(expected string) {
		t.Helper()
		a, err := s.app(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		active, err := s.deployRecord(ctx, a.Active)
		if err != nil {
			t.Fatal(err)
		}
		detail, err := cli.ContainerInspect(ctx, active.ContainerID, client.ContainerInspectOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if detail.Container.HostConfig == nil || len(detail.Container.HostConfig.PortBindings) != 0 {
			t.Fatal("deploy published a host port")
		}
		address := ""
		for _, netState := range detail.Container.NetworkSettings.Networks {
			if netState != nil && netState.NetworkID == n.ID {
				address = netState.IPAddress.String()
			}
		}
		browser := http.Client{Timeout: 2 * time.Second}
		resp, err := browser.Get("http://" + net.JoinHostPort(address, "8080") + "/ready")
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 128))
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || string(data) != expected+":saved-marker" {
			t.Fatalf("endpoint/volume: %d %q %v", resp.StatusCode, data, err)
		}
	}
	save(1)
	queue(deployInput{Revision: 1}, "succeeded")
	check("first")
	first, err := s.app(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Variables = []Variable{{Name: "VERSION", Value: "second"}}
	save(2)
	queue(deployInput{Revision: 2, ConfirmDowntime: true}, "succeeded")
	check("second")
	cfg.Variables = append(cfg.Variables, Variable{Name: "FAIL_READY", Value: "yes"})
	save(3)
	queue(deployInput{Revision: 3, ConfirmDowntime: true}, "failed")
	check("second")
	queue(deployInput{Revision: 3, Mode: "rollback", SourceID: first.Active, ConfirmDowntime: true}, "succeeded")
	check("first")
	cfg.Mounts = nil
	cfg.Variables = []Variable{{Name: "VERSION", Value: "shadow-one"}, {Name: "STATELESS", Value: "yes"}}
	save(5)
	queue(deployInput{Revision: 5, ConfirmDowntime: true}, "succeeded")
	check("shadow-one")
	cfg.Variables[0].Value = "shadow-two"
	save(6)
	queue(deployInput{Revision: 6, Mode: "upgrade"}, "succeeded")
	check("shadow-two")
	control := func(action string) {
		t.Helper()
		a, err := s.app(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		d, err := s.deployRecord(ctx, a.Active)
		if err != nil {
			t.Fatal(err)
		}
		c, err := engine.Container(ctx, d.ContainerID)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.ControlContainer(ctx, c, action, func() error {
			if action == "remove" && c.State == "running" {
				if err := engine.Change(ctx, c.ID, docker.Change{Action: "stop"}); err != nil {
					return err
				}
			}
			return engine.Change(ctx, c.ID, docker.Change{Action: action})
		}); err != nil {
			t.Fatal(action, err)
		}
	}
	checkRuntime := func(want string) {
		t.Helper()
		a, err := s.app(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		containers, err := engine.Containers(ctx)
		s.runtime(ctx, &a, containerIndex(containers), err)
		if a.Runtime != want {
			t.Fatalf("runtime=%s, want %s", a.Runtime, want)
		}
	}
	control("stop")
	checkRuntime("stopped")
	control("start")
	control("restart")
	control("pause")
	checkRuntime("paused")
	control("resume")
	check("shadow-two")
	control("remove")
	checkRuntime("missing")
	app, err := s.app(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	queue(deployInput{Revision: app.Revision}, "succeeded")
	check("shadow-two")
	plan, err := s.deletionPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(deleteInput{Revision: plan.Revision, ConfirmName: plan.Name, Evidence: plan.Evidence})
	if result := s.Execute(ctx, platform.Job{Operation: "app.delete", Target: "app:" + id, Payload: payload}); result.State != "succeeded" {
		t.Fatal(result)
	}
	if _, err := engine.Volume(ctx, volume.Volume.Name); err != nil {
		t.Fatal("volume was removed", err)
	}
}
func errorsMissing(err error) bool { return err == docker.ErrMissing || errdefs.IsNotFound(err) }
