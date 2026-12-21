package compose

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/moby/moby/client"
)

func TestLocalComposePlugin(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !strings.HasPrefix(socket, "/") {
		t.Skip("requires an isolated local Linux daemon and Compose plugin")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	runner := NewCLI(socket)
	if !runner.Available(ctx) {
		t.Fatal("configured Compose plugin is not available")
	}
	engine, err := docker.NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	cli, err := client.New(client.WithHost("unix://" + socket))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	run := "phase2-" + platform.RandomToken()[:12]
	dir := t.TempDir()
	source := filepath.Join(dir, "compose.yaml")
	contents := strings.ReplaceAll(sourceFixture, `    ports: ["127.0.0.1:8080:80"]`+"\n", "")
	if err = os.WriteFile(source, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "app.env"), []byte("FIXTURE=first"), 0600); err != nil {
		t.Fatal(err)
	}
	db, err := platform.OpenState(ctx, platform.Config{Mode: "local", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	jobs := platform.NewJobs(db, nil, func(error) {})
	s := New(db, jobs, engine, runner, dir)
	doc, err := s.load(run, "compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	id := platform.RandomToken()
	if _, err = db.Exec("INSERT INTO projects VALUES(?,?,?,?,'[]',0,1)", id, run, "compose.yaml", doc.fingerprint); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, release := context.WithTimeout(context.Background(), 40*time.Second)
		defer release()
		found, err := engine.Containers(cleanup)
		if err != nil {
			t.Error(err)
			return
		}
		for _, c := range found {
			if c.ComposeProject != run {
				continue
			}
			current, err := cli.ContainerInspect(cleanup, c.ID, client.ContainerInspectOptions{})
			if err != nil || current.Container.ID != c.ID || current.Container.Config == nil || current.Container.Config.Labels["com.docker.compose.project"] != run {
				t.Error("invalid fixture container identity")
				continue
			}
			if _, err = cli.ContainerRemove(cleanup, c.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
				t.Error(err)
			}
		}
		groups, err := engine.Networks(cleanup)
		if err != nil {
			t.Error(err)
			return
		}
		for _, n := range groups {
			if n.Name != run+"_default" {
				continue
			}
			current, err := cli.NetworkInspect(cleanup, n.ID, client.NetworkInspectOptions{})
			if err != nil || current.Network.ID != n.ID || current.Network.Labels["com.docker.compose.project"] != run {
				t.Error("invalid fixture network identity")
				continue
			}
			if _, err = cli.NetworkRemove(cleanup, n.ID, client.NetworkRemoveOptions{}); err != nil {
				t.Error(err)
			}
		}
	}()
	execute := func(action string, revision int) platform.JobResult {
		return s.Execute(ctx, platform.Job{Target: "compose:" + id, Payload: []byte(fmt.Sprintf(`{"action":%q,"expectedRevision":%d}`, action, revision))})
	}
	if result := execute("up", 1); result.State != "succeeded" {
		t.Fatal(result)
	}
	group, err := s.groups(ctx)
	if err != nil || len(group[run]) != 2 {
		t.Fatalf("two services expected, got %v %v", group[run], err)
	}
	if err = os.WriteFile(filepath.Join(dir, "app.env"), []byte("FIXTURE=external-change"), 0600); err != nil {
		t.Fatal(err)
	}
	if result := execute("stop", 2); result.State != "failed" {
		t.Fatal("external edit was not detected", result)
	}
	group, err = s.groups(ctx)
	if err != nil || len(group[run]) != 2 {
		t.Fatal("fixture changed unexpectedly", err)
	}
	for _, item := range group[run] {
		if item.State != "running" {
			t.Fatal("stale action stopped a fixture", item)
		}
	}
}
