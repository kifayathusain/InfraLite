package compose

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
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
	if socket == "" {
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
	host := socket
	if strings.HasPrefix(socket, "/") {
		host = "unix://" + socket
	}
	cli, err := client.New(client.WithHost(host))
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	run := "phase2-" + platform.RandomToken()[:12]
	dir := t.TempDir()
	source := filepath.Join(dir, "compose.yaml")
	contents := strings.ReplaceAll(strings.ReplaceAll(sourceFixture, `"60"`, `"120"`), `    ports: ["127.0.0.1:8080:80"]`+"\n", "")
	if image := os.Getenv("INFRALITE_TEST_DOCKER_IMAGE"); image != "" {
		contents = strings.ReplaceAll(contents, "alpine:3.23", image)
	}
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
	effective, err := doc.spec.effective()
	if err != nil {
		t.Fatal(err)
	}
	if err = runner.Apply(ctx, run, dir, "up", effective); err != nil {
		t.Fatal(err)
	}
	groups, err := s.groups(ctx)
	if err != nil || len(groups[run]) != 2 {
		t.Fatalf("discover: %v %v", groups[run], err)
	}
	request := httptest.NewRequest("POST", "/projects/import", strings.NewReader(fmt.Sprintf(`{"name":%q,"source":"compose.yaml"}`, run)))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	s.importProject(response, request)
	var project Project
	if response.Code != 201 || json.Unmarshal(response.Body.Bytes(), &project) != nil {
		t.Fatalf("import %d: %s", response.Code, response.Body)
	}
	var target, other string
	for _, c := range groups[run] {
		if c.Service == "app" {
			target = c.ID
		} else {
			other = c.ID
		}
	}
	before, err := engine.Container(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"restart", "stop", "start", "remove"} {
		c, err := engine.Container(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		change := docker.Change{Action: action}
		err = s.ControlContainer(ctx, c, action, func() error { return engine.Change(ctx, target, change) })
		if action == "remove" {
			if err == nil {
				t.Fatal("removed a Compose workload directly")
			}
		} else if err != nil {
			t.Fatal(action, err)
		}
	}
	after, err := engine.Container(ctx, other)
	if err != nil || before.State != after.State || before.StartedAt != after.StartedAt {
		t.Fatal("unrelated Compose service changed", err)
	}
	execute := func(action string, revision int) platform.JobResult {
		return s.Execute(ctx, platform.Job{Target: "compose:" + project.ID, Payload: []byte(fmt.Sprintf(`{"action":%q,"expectedRevision":%d}`, action, revision))})
	}
	if err = os.WriteFile(filepath.Join(dir, "app.env"), []byte("FIXTURE=external-change"), 0600); err != nil {
		t.Fatal(err)
	}
	if result := execute("stop", 1); result.State != "failed" {
		t.Fatal("external edit was not detected", result)
	}
	group, err := s.groups(ctx)
	if err != nil || len(group[run]) != 2 {
		t.Fatal("fixture changed unexpectedly", err)
	}
	for _, item := range group[run] {
		if item.State != "running" {
			t.Fatal("stale action stopped a fixture", item)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "app.env"), []byte("FIXTURE=first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := engine.Change(ctx, target, docker.Change{Action: "stop"}); err != nil {
		t.Fatal(err)
	}
	input := removeContainerInput{ID: target, Revision: project.Revision}
	_, plan, err := s.containerRemoval(ctx, project.ID, platform.Administrator, input)
	if err != nil {
		t.Fatal(err)
	}
	input.Confirmation, input.ConfirmName = plan.Confirmation, plan.Container.Name
	raw, _ := json.Marshal(input)
	job := platform.Job{Operation: "compose.remove", Actor: platform.Administrator, Target: "compose:" + project.ID, Payload: raw}
	if result := s.Execute(ctx, job); result.State != "succeeded" {
		t.Fatal(result)
	}
	if _, err := engine.Container(ctx, target); err != docker.ErrMissing {
		t.Fatal("the confirmed container was not removed", err)
	}
	survivor, err := engine.Container(ctx, other)
	if err != nil || survivor.StartedAt != before.StartedAt {
		t.Fatal("unrelated service was changed by removal", err)
	}

}
