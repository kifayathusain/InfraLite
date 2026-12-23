package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/containerd/errdefs"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"
)

// TestLocalDockerFixture mutates only objects carrying this run's label.
func TestLocalDockerFixture(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if socket == "" {
		t.Skip("set INFRALITE_TEST_DOCKER_SOCKET to an isolated local Docker daemon")
	}
	fixtureImage := os.Getenv("INFRALITE_TEST_DOCKER_IMAGE")
	if fixtureImage == "" {
		t.Fatal("set INFRALITE_TEST_DOCKER_IMAGE to a preloaded Linux Alpine image on the isolated daemon")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	engine, err := NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	image, err := engine.Image(ctx, fixtureImage)
	if err != nil {
		t.Fatalf("preloaded fixture image: %v", err)
	}
	run := platform.RandomToken()[:16]
	prefix := "infralite-fixture-" + run
	db, err := platform.OpenState(ctx, platform.Config{Mode: "local", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(engine, "local")
	s.EnableLifecycle(db, engine, nil, func(err error) { t.Error(err) })
	s.EnableHousekeeping(engine)
	const runLabel = "io.infralite.test-run"
	var volumes, containers []string
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
		defer done()
		for _, id := range containers {
			view, err := engine.client.ContainerInspect(cleanup, id, client.ContainerInspectOptions{})
			if errdefs.IsNotFound(err) {
				continue
			}
			if err != nil || view.Container.ID != id || view.Container.Config == nil || view.Container.Config.Labels[runLabel] != run {
				t.Errorf("identify fixture container %s before teardown: %v", id, err)
				continue
			}
			if _, err = engine.client.ContainerRemove(cleanup, id, client.ContainerRemoveOptions{Force: true}); err != nil {
				t.Errorf("remove fixture container: %v", err)
			}
		}

		for _, name := range volumes {
			if err := engine.RemoveVolume(cleanup, name, run); err != nil && !errors.Is(err, ErrMissing) {
				t.Errorf("remove fixture volume: %v", err)
			}
		}
	}()
	createVolume := func(suffix string) string {
		t.Helper()
		name := prefix + "-" + suffix
		if err := engine.CreateVolume(ctx, name, run); err != nil {
			t.Fatal(err)
		}
		volumes = append(volumes, name)
		if _, err := db.ExecContext(ctx, "INSERT INTO managed_volumes VALUES (?,?)", name, run); err != nil {
			t.Fatal(err)
		}
		return name
	}
	createContainer := func(suffix, volume string, manageable bool, args ...string) string {
		t.Helper()
		labels := map[string]string{runLabel: run}
		if manageable {
			labels[eligibleLabel] = "true"
		}
		result, err := engine.client.ContainerCreate(ctx, client.ContainerCreateOptions{
			Name: prefix + "-" + suffix, Config: &container.Config{Image: image.ID, Labels: labels, Cmd: args},
			HostConfig: &container.HostConfig{NetworkMode: "none", Mounts: []mount.Mount{{Type: mount.TypeVolume, Source: volume, Target: "/fixture"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		containers = append(containers, result.ID)
		return result.ID
	}
	execute := func(target, operation string, payload any) platform.JobResult {
		t.Helper()
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return s.execute(ctx, platform.Job{Target: target, Operation: operation, Actor: platform.Administrator, Payload: raw})
	}
	change := func(id, action string) {
		t.Helper()
		item, err := s.current(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		a := Change{Action: action, ExpectedRevision: item.Revision}
		if action == "remove" {
			a.Confirmation = s.confirmation(platform.Administrator, "remove", id, item.Revision)
			a.ConfirmName = item.Name
		}
		if result := execute(id, "container."+action, a); result.State != "succeeded" {
			t.Fatalf("%s %s: %+v", id, action, result)
		}
	}
	used, unused := createVolume("used"), createVolume("unused")
	sentinel := createContainer("sentinel", used, false, "sleep", "120")
	if err := engine.Change(ctx, sentinel, Change{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	original, err := s.current(ctx, sentinel)
	if err != nil || original.Ownership != "discovered" {
		t.Fatalf("sentinel: %+v %v", original, err)
	}
	workload := createContainer("workload", used, false, "sh", "-c", "printf preserved > /fixture/marker; echo fixture-running; exec sleep 120")
	change(workload, "enable-control")
	change(workload, "start")
	change(workload, "stop")
	change(workload, "start")
	change(workload, "restart")
	change(workload, "enable-management")
	change(workload, "release-control")
	released, err := s.current(ctx, workload)
	if err != nil || released.State != "running" || released.Ownership != "discovered" {
		t.Fatal("release changed runtime or kept management", err)
	}
	change(workload, "enable-management")
	inventory, err := engine.Containers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	seenWorkload, seenSentinel := false, false
	for _, item := range inventory {
		if item.ID == workload {
			seenWorkload = item.State == "running"
		}
		if item.ID == sentinel {
			seenSentinel = item.Ownership == "discovered"
		}
	}
	if !seenWorkload || !seenSentinel {
		t.Fatal("inventory did not match both Engine fixtures")
	}
	fixture, err := s.current(ctx, workload)
	if err != nil {
		t.Fatal(err)
	}
	restart := "unless-stopped"
	memory, cpus := int64(64<<20), int64(100_000_000)
	update := execute(workload, "container.update", Change{Action: "update", ExpectedRevision: fixture.Revision, RestartPolicy: &restart, MemoryBytes: &memory, NanoCPUs: &cpus})
	if update.State != "succeeded" {
		t.Fatalf("resource update: %+v, ownership %s, restart policy %q", update, fixture.Ownership, fixture.RestartPolicy)
	}
	fixture, err = s.current(ctx, workload)
	if err != nil || fixture.Ownership != "managed" || fixture.RestartPolicy != restart || fixture.MemoryBytes != memory || fixture.NanoCPUs != cpus {
		t.Fatalf("updated settings: %+v %v", fixture, err)
	}
	stats, err := engine.Stats(ctx, workload)
	if err != nil || stats.SampledAt.IsZero() {
		t.Fatalf("container stats: %+v %v", stats, err)
	}
	deadline := time.Now().Add(5 * time.Second)
	observed := false
	for time.Now().Before(deadline) {
		logs, err := engine.Logs(ctx, workload, LogOptions{Tail: 10, Stream: "both"})
		if err != nil {
			t.Fatal(err)
		}
		var reader io.Reader = logs.Body
		if logs.Multiplexed {
			reader = &dockerFrames{reader: reader}
		}
		data, err := io.ReadAll(io.LimitReader(reader, 4096))
		logs.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "fixture-running") {
			observed = true
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !observed {
		t.Fatal("workload did not emit its readiness log")
	}
	change(workload, "pause")
	change(workload, "resume")
	change(workload, "restart")
	change(workload, "stop")
	change(workload, "remove")
	if _, err := engine.Container(ctx, workload); !errors.Is(err, ErrMissing) {
		t.Fatal("workload not removed", err)
	}
	readerID := createContainer("reader", used, false, "sh", "-c", `test "$(cat /fixture/marker)" = preserved`)
	if err := engine.Change(ctx, readerID, Change{Action: "start"}); err != nil {
		t.Fatal(err)
	}
	wait := engine.client.ContainerWait(ctx, readerID, client.ContainerWaitOptions{})
	select {
	case status := <-wait.Result:
		if status.StatusCode != 0 {
			t.Fatalf("volume marker did not survive: %+v", status)
		}
	case err := <-wait.Error:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	current, err := s.current(ctx, sentinel)
	if err != nil || current.State != "running" || current.ID != original.ID {
		t.Fatalf("sentinel changed: %+v %v", current, err)
	}
	target := CleanupTarget{Kind: "volumes", ID: unused}
	preview, err := s.cleanupState(ctx, target)
	if err != nil || preview.BlockedReason != "" {
		t.Fatalf("unused volume preview: %+v %v", preview, err)
	}
	token := s.confirmation(platform.Administrator, "cleanup", target.Kind, unused, cleanupRevision(preview))
	_ = createContainer("late", unused, false, "sleep", "120")
	result := execute("volumes:"+unused, "cleanup.apply", CleanupApply{CleanupTarget: target, Confirmation: token, ConfirmVolume: unused})
	if result.State != "failed" {
		t.Fatal("stale volume cleanup succeeded", result)
	}
	if _, err := engine.Volume(ctx, unused); err != nil {
		t.Fatal("late attachment volume missing", err)
	}
}

func TestLocalDockerSocketRecovery(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if socket == "" || os.Getenv("INFRALITE_TEST_SOCKET_RENAME") != "1" {
		t.Skip("set INFRALITE_TEST_SOCKET_RENAME=1 only inside a disposable isolated daemon")
	}
	info, err := os.Lstat(socket)
	if err != nil || info.Mode()&os.ModeSocket == 0 {
		t.Fatalf("expected a disposable Unix socket: %v", err)
	}
	engine, err := NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := engine.Containers(ctx); err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	displaced := socket + ".infralite-" + platform.RandomToken()[:12]
	if err := os.Rename(socket, displaced); err != nil {
		t.Fatal(err)
	}
	restored := false
	defer func() {
		if !restored {
			if err := os.Rename(displaced, socket); err != nil {
				t.Error(err)
			}
		}
	}()
	if _, err := engine.Containers(ctx); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable socket: %v", err)
	}
	if err := os.Rename(displaced, socket); err != nil {
		t.Fatal(err)
	}
	restored = true
	if _, err := engine.Containers(ctx); err != nil {
		t.Fatalf("recover without restart: %v", err)
	}
}

func TestLocalDockerPublicPull(t *testing.T) {
	socket, ref := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET"), os.Getenv("INFRALITE_TEST_PUBLIC_PULL")
	if socket == "" || ref == "" {
		t.Skip("set INFRALITE_TEST_PUBLIC_PULL on a disposable daemon to verify an anonymous registry pull")
	}
	normalized, err := normalizedPublic(ref)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	engine, err := NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	id, err := engine.Pull(ctx, normalized)
	if err != nil || !imageID.MatchString(id) {
		t.Fatalf("pulled ID %q: %v", id, err)
	}
	found, err := engine.Image(ctx, id)
	if err != nil || found.ID != id || len(found.Digests) == 0 {
		t.Fatalf("pulled image metadata: %+v %v", found, err)
	}
}

func TestLocalDockerNetworkAndImageCleanup(t *testing.T) {
	socket, ref := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET"), os.Getenv("INFRALITE_TEST_DOCKER_IMAGE")
	if socket == "" || ref == "" {
		t.Skip("use a disposable Linux daemon with a preloaded Alpine image")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	engine, err := NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "local", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := NewService(engine, "local")
	s.EnableLifecycle(db, engine, nil, func(err error) { t.Error(err) })
	s.EnableHousekeeping(engine)
	const fixtureLabel = "io.infralite.test-run"
	run := platform.RandomToken()[:16]
	labels := map[string]string{fixtureLabel: run, eligibleLabel: "true"}
	image, err := engine.Image(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	netFixture, err := engine.client.NetworkCreate(ctx, "infralite-fixture-"+run, client.NetworkCreateOptions{Driver: "bridge", Internal: true, Labels: labels})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, release := context.WithTimeout(context.Background(), 10*time.Second)
		defer release()
		current, err := engine.client.NetworkInspect(cleanup, netFixture.ID, client.NetworkInspectOptions{})
		if err != nil || current.Network.ID != netFixture.ID || current.Network.Labels[fixtureLabel] != run {
			t.Errorf("identify the fixture network before teardown: %v", err)
			return
		}
		if _, err = engine.client.NetworkRemove(cleanup, netFixture.ID, client.NetworkRemoveOptions{}); err != nil {
			t.Error(err)
		}
	}()
	ctr, err := engine.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: "infralite-fixture-" + run, Config: &container.Config{Image: image.ID, Labels: labels, Cmd: []string{"sleep", "90"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		cleanup, release := context.WithTimeout(context.Background(), 10*time.Second)
		defer release()
		current, err := engine.client.ContainerInspect(cleanup, ctr.ID, client.ContainerInspectOptions{})
		if err != nil || current.Container.ID != ctr.ID || current.Container.Config == nil || current.Container.Config.Labels[fixtureLabel] != run {
			t.Errorf("identify the fixture container before teardown: %v", err)
			return
		}
		if _, err = engine.client.ContainerRemove(cleanup, ctr.ID, client.ContainerRemoveOptions{Force: true}); err != nil {
			t.Error(err)
		}
	}()
	execute := func(operation, target string, data any) {
		t.Helper()
		raw, err := json.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		outcome := s.execute(ctx, platform.Job{Operation: operation, Actor: platform.Administrator, Target: target, Payload: raw})
		if outcome.State != "succeeded" {
			t.Fatalf("%s: %+v", operation, outcome)
		}
	}
	change := func(action string, network string) {
		t.Helper()
		current, err := s.current(ctx, ctr.ID)
		if err != nil {
			t.Fatal(err)
		}
		execute("container."+action, ctr.ID, Change{Action: action, ExpectedRevision: current.Revision, NetworkID: network})
	}
	change("enable-management", "")
	change("start", "")
	change("connect", netFixture.ID)
	if detail, err := s.resource(ctx, "networks", netFixture.ID); err != nil || len(detail.Dependencies) != 1 || detail.Dependencies[0].ID != ctr.ID {
		t.Fatalf("network dependency: %+v %v", detail, err)
	}
	change("disconnect", netFixture.ID)
	if detail, err := s.resource(ctx, "networks", netFixture.ID); err != nil || len(detail.Dependencies) != 0 {
		t.Fatalf("disconnect dependency: %+v %v", detail, err)
	}

	var root bytes.Buffer
	writer := tar.NewWriter(&root)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	stream, err := engine.client.ImageImport(ctx, client.ImageImportSource{Source: bytes.NewReader(root.Bytes()), SourceName: "-"}, "", client.ImageImportOptions{
		Changes: []string{"LABEL " + imageCleanup + "=true " + fixtureLabel + "=" + run},
	})
	if err != nil {
		t.Fatal(err)
	}
	var imported struct{ Status string }
	err = json.NewDecoder(stream).Decode(&imported)
	stream.Close()
	id := strings.TrimSpace(imported.Status)
	if err != nil || !imageID.MatchString(id) {
		t.Fatalf("import disposable image: %q %v", id, err)
	}
	defer func() {
		cleanup, release := context.WithTimeout(context.Background(), 10*time.Second)
		defer release()
		current, err := engine.client.ImageInspect(cleanup, id)
		if errdefs.IsNotFound(err) {
			return
		}
		if err != nil || current.ID != id || current.Config == nil || current.Config.Labels[fixtureLabel] != run {
			t.Errorf("identify fixture image before teardown: %v", err)
			return
		}
		if err = engine.RemoveImage(cleanup, id); err != nil {
			t.Error(err)
		}
	}()
	target := CleanupTarget{Kind: "images", ID: id}
	preview, err := s.cleanupState(ctx, target)
	if err != nil || preview.BlockedReason != "" {
		t.Fatalf("dangling image preview: %+v %v", preview, err)
	}
	if err = s.ScheduleImageCleanup(id); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "INSERT INTO protected_images(id) VALUES(?)", id); err != nil {
		t.Fatal(err)
	}
	attempt := platform.Job{Operation: "cleanup.scheduled-image", Target: "images:" + id}
	if result := s.execute(ctx, attempt); result.State != "failed" {
		t.Fatalf("scheduled cleanup accepted a protected image: %+v", result)
	}
	if _, err = db.ExecContext(ctx, "DELETE FROM protected_images WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	execute(attempt.Operation, attempt.Target, struct{}{})
	if _, err = engine.Image(ctx, id); !errors.Is(err, ErrMissing) {
		t.Fatalf("image still exists: %v", err)
	}
	if _, err = engine.Image(ctx, image.ID); err != nil {
		t.Fatalf("fixture's unrelated image changed: %v", err)
	}
}

func TestLocalHTTPHealthCheck(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	imageRef := os.Getenv("INFRALITE_TEST_HTTP_IMAGE")
	if socket == "" || imageRef == "" {
		t.Skip("set the isolated Docker socket and a preloaded HTTP fixture image with wget")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	defer cancel()
	engine, err := NewEngine(socket, "")
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	image, err := engine.Image(ctx, imageRef)
	if err != nil {
		t.Fatal(err)
	}
	run := platform.RandomToken()
	label := "io.infralite.health-fixture"
	network, err := engine.client.NetworkCreate(ctx, "infralite-health-"+run[:12], client.NetworkCreateOptions{Driver: "bridge", Labels: map[string]string{label: run}})
	if err != nil {
		t.Fatal(err)
	}
	identity := WorkloadIdentity{AppID: run, DeploymentID: platform.RandomToken()}
	defer func() {
		cleanup, release := context.WithTimeout(context.Background(), 25*time.Second)
		defer release()
		if identity.ContainerID != "" {
			if err := engine.ChangeWorkload(cleanup, identity, "stop"); err != nil {
				t.Error(err)
			}
			if err := engine.ChangeWorkload(cleanup, identity, "remove"); err != nil {
				t.Error(err)
			}
		}
		observed, err := engine.client.NetworkInspect(cleanup, network.ID, client.NetworkInspectOptions{})
		if err != nil || observed.Network.ID != network.ID || observed.Network.Labels[label] != run {
			t.Error("fixture network identity changed", err)
			return
		}
		if _, err := engine.client.NetworkRemove(cleanup, network.ID, client.NetworkRemoveOptions{}); err != nil {
			t.Error(err)
		}
	}()
	identity.ContainerID, err = engine.CreateWorkload(ctx, Workload{AppID: run, DeploymentID: identity.DeploymentID,
		Name: "infralite-health-" + run[:12], ImageID: image.ID, NetworkID: network.ID, InternalPort: 80,
		RestartPolicy: "no", HealthPath: "/", HealthTimeout: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.ChangeWorkload(ctx, identity, "start"); err != nil {
		t.Fatal(err)
	}
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		c, err := engine.Container(ctx, identity.ContainerID)
		if err != nil {
			t.Fatal(err)
		}
		if c.Health == "healthy" {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("configured health check did not become healthy, last state: %s", c.Health)
		case <-timer.C:
		}
	}
}
