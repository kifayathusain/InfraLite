package postgres

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/moby/moby/client"
)

type failedStart struct{ *docker.Engine }

func (failedStart) ChangeWorkload(context.Context, docker.WorkloadIdentity, string) error {
	return docker.ErrUnavailable
}

func TestLocalPostgresProvision(t *testing.T) {
	socket := os.Getenv("INFRALITE_TEST_DOCKER_SOCKET")
	if !strings.HasPrefix(socket, "/") {
		t.Skip("requires a disposable daemon with the official PostgreSQL fixture image")
	}
	ctx, done := context.WithTimeout(t.Context(), 2*time.Minute)
	defer done()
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
	s := fixtureService(t, ctx, engine)
	image, err := engine.Image(ctx, "postgres:18-alpine")
	if err != nil || len(image.Digests) == 0 {
		t.Fatalf("fixture lacks an official digest: %v", err)
	}
	ref := image.Digests[0]
	if !strings.HasPrefix(ref, "docker.io/") {
		ref = "docker.io/library/" + strings.TrimPrefix(ref, "library/")
	}
	queue := func(name string) platform.Job {
		t.Helper()
		in := provisionRequest{Name: name, Image: ref}
		job, err := s.jobs.Submit(ctx, platform.Administrator, "postgres.provision", "postgres-name:"+name, platform.RandomToken(), "fixture", in)
		if err != nil {
			t.Fatal(err)
		}
		job.Payload, _ = json.Marshal(in)
		return job
	}
	job := queue("private-postgres")
	out := s.Execute(ctx, job)
	if out.State != "succeeded" {
		t.Fatal(out)
	}
	i, err := s.instance(ctx, job.ID)
	if err != nil {
		t.Fatal(err)
	}
	target := docker.WorkloadIdentity{AppID: i.ID, DeploymentID: i.ID, ContainerID: i.ContainerID}
	info, err := cli.ContainerInspect(ctx, i.ContainerID, client.ContainerInspectOptions{})
	if err != nil || len(info.Container.HostConfig.PortBindings) != 0 {
		t.Fatal("expected unpublished PostgreSQL", err)
	}
	for _, entry := range info.Container.Config.Env {
		if strings.HasPrefix(entry, "POSTGRES_PASSWORD=") {
			t.Fatal("secret leaked into Docker environment")
		}
	}
	conn, err := s.open(ctx, i, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.Exec(ctx, "CREATE TABLE public.keep(value integer); INSERT INTO public.keep VALUES(42)")
	closeConnection(conn)
	if err != nil {
		t.Fatal(err)
	}
	if err = engine.ChangeWorkload(ctx, target, "stop"); err != nil {
		t.Fatal(err)
	}
	if err = engine.ChangeWorkload(ctx, target, "start"); err != nil {
		t.Fatal(err)
	}
	var persisted int
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		conn, err = s.open(ctx, i, "")
		if err == nil {
			err = conn.QueryRow(ctx, "SELECT value FROM public.keep").Scan(&persisted)
			closeConnection(conn)
			break
		}
	}
	if err != nil || persisted != 42 {
		t.Fatalf("data did not persist: %d %v", persisted, err)
	}
	foreign := queue("foreign-volume")
	volume := "infralite-pg-" + foreign.ID[:16] + "-data"
	if _, err = cli.VolumeCreate(ctx, client.VolumeCreateOptions{Name: volume, Labels: map[string]string{"fixture": "foreign"}}); err != nil {
		t.Fatal(err)
	}
	if result := s.Execute(ctx, foreign); result.State != "needs_review" {
		t.Fatal(result)
	}
	if v, err := cli.VolumeInspect(ctx, volume, client.VolumeInspectOptions{}); err != nil || v.Volume.Labels["fixture"] != "foreign" {
		t.Fatal("changed pre-existing volume", err)
	}
	s.provisioner = failedStart{engine}
	failed := queue("failed-init")
	if result := s.Execute(ctx, failed); result.State != "needs_review" {
		t.Fatal(result)
	}
	if _, err = cli.VolumeInspect(ctx, "infralite-pg-"+failed.ID[:16]+"-data", client.VolumeInspectOptions{}); err != nil {
		t.Fatal("failed initialization erased the volume", err)
	}
}
