package docker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

func TestCleanupRechecksVolumeDependenciesAndIdentity(t *testing.T) {
	ctx := context.Background()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	demo := NewDemo()
	s := NewService(demo, "demo")
	s.EnableLifecycle(db, demo, nil, func(err error) { t.Error(err) })
	s.EnableHousekeeping(demo)
	execute := func(operation, target string, payload any) platform.JobResult {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return s.execute(ctx, platform.Job{ID: "test-operation", Actor: platform.Administrator, Operation: operation, Target: target, Payload: raw})
	}
	const name = "unused-test"
	if result := execute("volume.create", "volumes:"+name, VolumeInput{Name: name}); result.State != "succeeded" {
		t.Fatal(result)
	}
	target := CleanupTarget{Kind: "volumes", ID: name}
	prior, err := s.cleanupState(ctx, target)
	if err != nil || prior.BlockedReason != "" {
		t.Fatalf("preview: %+v %v", prior, err)
	}
	token := s.confirmation(platform.Administrator, "cleanup", prior.Kind, prior.ID, cleanupRevision(prior))
	input := CleanupApply{CleanupTarget: target, Confirmation: token}
	if _, err = s.validCleanup(ctx, platform.Administrator, input); !errors.Is(err, errForbidden) {
		t.Fatal("volume confirmation was not required", err)
	}
	input.ConfirmVolume = name
	c := demo.containers[demoContainer]
	c.Mounts = append(c.Mounts, Mount{Type: "volume", Name: name, Destination: "/tmp"})
	demo.containers[demoContainer] = c
	if result := execute("cleanup.apply", "volumes:"+name, input); result.State != "failed" {
		t.Fatal("attached volume was deleted", result)
	}
	if _, err := demo.Volume(ctx, name); err != nil {
		t.Fatal("attached volume missing", err)
	}
	c.Mounts = c.Mounts[:len(c.Mounts)-1]
	demo.containers[demoContainer] = c
	if result := execute("cleanup.apply", "volumes:"+name, input); result.State != "succeeded" {
		t.Fatal(result)
	}
	if _, err := demo.Volume(ctx, name); !errors.Is(err, ErrMissing) {
		t.Fatal("unused volume not removed", err)
	}
	if _, err := demo.Volume(ctx, "demo-data"); err != nil {
		t.Fatal("existing workload volume missing")
	}
	if err := demo.CreateVolume(ctx, name, "new-identity"); err != nil {
		t.Fatal(err)
	}
	if result := execute("cleanup.apply", "volumes:"+name, input); result.State != "failed" {
		t.Fatal("replacement volume was deleted", result)
	}
}

func TestImageProtectionAndNetworkChanges(t *testing.T) {
	ctx := context.Background()
	db, err := platform.OpenState(ctx, platform.Config{Mode: "demo", DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	demo := NewDemo()
	s := NewService(demo, "demo")
	s.EnableLifecycle(db, demo, nil, func(err error) { t.Error(err) })
	s.EnableHousekeeping(demo)
	active := "sha256:" + strings.Repeat("a", 64)
	clean := "sha256:" + strings.Repeat("d", 64)
	for _, item := range []struct {
		id      string
		blocked bool
	}{{active, true}, {clean, false}} {
		preview, err := s.cleanupState(ctx, CleanupTarget{Kind: "images", ID: item.id})
		if err != nil || (preview.BlockedReason != "") != item.blocked {
			t.Fatalf("image preview %+v %v", preview, err)
		}
	}
	if _, err := db.Exec("INSERT INTO protected_images VALUES (?)", clean); err != nil {
		t.Fatal(err)
	}
	preview, err := s.cleanupState(ctx, CleanupTarget{Kind: "images", ID: clean})
	if err != nil || preview.BlockedReason == "" {
		t.Fatal("protected dangling image was considered removable", err)
	}
	network := strings.Repeat("c", 64)
	for _, action := range []string{"connect", "disconnect"} {
		c, err := s.current(ctx, demoContainer)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(Change{Action: action, ExpectedRevision: c.Revision, NetworkID: network})
		if err != nil {
			t.Fatal(err)
		}
		result := s.execute(ctx, platform.Job{Operation: "container." + action, Target: c.ID, Actor: platform.Administrator, Payload: raw})
		if result.State != "succeeded" {
			t.Fatalf("%s: %+v", action, result)
		}
	}
	for _, invalid := range []string{"localhost:5000/private:1", "my-caddy:5000/test", "http://docker.io/foo", "not a reference"} {
		if _, err := normalizedPublic(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	if ref, err := normalizedPublic("alpine:3"); err != nil || ref != "docker.io/library/alpine:3" {
		t.Fatalf("%q %v", ref, err)
	}
}
