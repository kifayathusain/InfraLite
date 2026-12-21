package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/moby/moby/client"
)

const postgresLabel = "io.infralite.postgres"
const postgresData = "/var/lib/postgresql"
const postgresPasswordFile = "/infralite-init-password"

var postgresDigest = regexp.MustCompile(`^docker\.io/library/postgres@sha256:[0-9a-f]{64}$`)

func (e *Engine) PostgresImage(ctx context.Context, ref string) (string, error) {
	if !postgresDigest.MatchString(ref) {
		return "", ErrConflict
	}
	image, err := e.client.ImageInspect(ctx, ref)
	if err != nil {
		return "", engineErr(err)
	}
	digest := strings.TrimPrefix(ref, "docker.io/library/")
	found := slices.ContainsFunc(image.RepoDigests, func(value string) bool {
		return strings.TrimPrefix(strings.TrimPrefix(value, "docker.io/"), "library/") == digest
	})
	if !found || image.Config == nil ||
		!slices.Contains(image.Config.Env, "PG_MAJOR=18") ||
		!slices.Contains(image.Config.Env, "PGDATA="+postgresData+"/18/docker") {
		return "", ErrConflict
	}
	return image.ID, nil
}

func (e *Engine) PostgresResources(ctx context.Context, key string) (string, string, error) {
	if !containerID.MatchString(key) {
		return "", "", ErrConflict
	}
	name := "infralite-pg-" + key[:16]
	volume := name + "-data"
	if _, err := e.Volume(ctx, volume); !errors.Is(err, ErrMissing) {
		if err == nil {
			err = ErrConflict
		}
		return "", "", err
	}
	if _, err := e.Network(ctx, name); !errors.Is(err, ErrMissing) {
		if err == nil {
			err = ErrConflict
		}
		return "", "", err
	}
	labels := map[string]string{postgresLabel: key}
	net, err := e.client.NetworkCreate(ctx, name, client.NetworkCreateOptions{Driver: "bridge", Internal: true, Labels: labels})
	if err != nil {
		return "", "", engineErr(err)
	}
	created, err := e.client.VolumeCreate(ctx, client.VolumeCreateOptions{Name: volume, Driver: "local", Labels: labels})
	if err != nil {
		return net.ID, "", engineErr(err)
	}
	if created.Volume.Name != volume || created.Volume.Labels[postgresLabel] != key || created.Volume.Driver != "local" {
		return net.ID, "", ErrConflict
	}
	return net.ID, volume, nil
}

func (e *Engine) NewPostgresWorkload(ctx context.Context, key, image, network, volume string, password []byte) (WorkloadIdentity, error) {
	target := WorkloadIdentity{AppID: key, DeploymentID: key}
	if !containerID.MatchString(key) {
		return target, ErrConflict
	}
	name := "infralite-pg-" + key[:16]
	n, err := e.client.NetworkInspect(ctx, network, client.NetworkInspectOptions{})
	if err != nil {
		return target, engineErr(err)
	}
	v, err := e.client.VolumeInspect(ctx, volume, client.VolumeInspectOptions{})
	if err != nil {
		return target, engineErr(err)
	}
	if n.Network.ID != network || !n.Network.Internal || n.Network.Labels[postgresLabel] != key ||
		v.Volume.Name != name+"-data" || v.Volume.Labels[postgresLabel] != key {
		return target, ErrConflict
	}
	target.ContainerID, err = e.CreateWorkload(ctx, Workload{AppID: key, DeploymentID: key, Name: name, Alias: name, ImageID: image, NetworkID: network,
		InternalPort: 5432, RestartPolicy: "unless-stopped",
		Environment: []string{"POSTGRES_PASSWORD_FILE=" + postgresPasswordFile},
		Mounts:      []WorkloadMount{{Type: "volume", Source: volume, Target: postgresData}},
	})
	if err != nil {
		return target, err
	}
	var data bytes.Buffer
	defer func() { clear(data.Bytes()) }()
	archive := tar.NewWriter(&data)
	if err = archive.WriteHeader(&tar.Header{Name: strings.TrimPrefix(postgresPasswordFile, "/"), Mode: 0600, Size: int64(len(password))}); err != nil {
		return target, err
	}
	if _, err = archive.Write(password); err != nil {
		return target, err
	}
	if err = archive.Close(); err != nil {
		return target, err
	}
	if _, err = e.inspectWorkload(ctx, target); err != nil {
		return target, err
	}
	if _, err = e.client.CopyToContainer(ctx, target.ContainerID, client.CopyToContainerOptions{DestinationPath: "/", Content: &data}); err != nil {
		return target, engineErr(err)
	}
	return target, nil
}

func (e *Engine) PostgresAddress(ctx context.Context, id WorkloadIdentity, network string) (string, error) {
	v, err := e.inspectWorkload(ctx, id)
	if err != nil {
		return "", err
	}
	n, err := e.client.NetworkInspect(ctx, network, client.NetworkInspectOptions{})
	if err != nil {
		return "", engineErr(err)
	}
	if !n.Network.Internal || n.Network.ID != network || n.Network.Labels[postgresLabel] != id.AppID ||
		v.NetworkSettings == nil || v.State == nil || !v.State.Running {
		return "", ErrConflict
	}
	// A containerized manager joins only its own instance network.
	if len(e.self) == 12 || containerID.MatchString(e.self) {
		me, err := e.client.ContainerInspect(ctx, e.self, client.ContainerInspectOptions{})
		if err == nil && strings.HasPrefix(me.Container.ID, e.self) && me.Container.Config != nil &&
			me.Container.Config.Labels[selfLabel] == "true" && me.Container.NetworkSettings != nil {
			joined := false
			for _, entry := range me.Container.NetworkSettings.Networks {
				joined = joined || entry != nil && entry.NetworkID == network
			}
			if !joined {
				if _, err = e.client.NetworkConnect(ctx, network, client.NetworkConnectOptions{Container: me.Container.ID}); err != nil {
					return "", engineErr(err)
				}
			}
		}
	}
	for _, entry := range v.NetworkSettings.Networks {
		if entry != nil && entry.NetworkID == network && entry.IPAddress.IsValid() {
			return entry.IPAddress.String(), nil
		}
	}
	return "", ErrUnavailable
}
