package docker

import (
	"context"
	"net/netip"
	"strconv"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const probeLabel = "io.infralite.probe"

func (e *Engine) SetProbeImage(image string) { e.probeImage = image }
func (e *Engine) readinessImage(ctx context.Context) string {
	if e.probeImage != "" {
		return e.probeImage
	}
	if len(e.self) < 12 {
		return ""
	}
	current, err := e.client.ContainerInspect(ctx, e.self, client.ContainerInspectOptions{})
	if err != nil || current.Container.Config == nil || current.Container.Config.Labels[selfLabel] != "true" {
		return ""
	}
	return current.Container.Image
}
func (e *Engine) networkProbe(ctx context.Context, image, networkID string, address netip.Addr, port int, path string) error {
	if !address.IsValid() || address.IsLoopback() || address.IsUnspecified() {
		return ErrConflict
	}
	local, err := e.Image(ctx, image)
	if err != nil {
		return err
	}
	token := platform.RandomToken()
	response, err := e.client.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name: "infralite-probe-" + token[:16],
		Config: &container.Config{
			Image: local.ID, User: "10001:10001", Labels: map[string]string{probeLabel: token},
			Entrypoint: []string{"/usr/local/bin/infralite"}, Cmd: []string{"probe", address.String(), strconv.Itoa(port), path},
		},
		HostConfig: &container.HostConfig{NetworkMode: container.NetworkMode(networkID), ReadonlyRootfs: true, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges:true"}},
	})
	if err != nil {
		return engineErr(err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		current, err := e.client.ContainerInspect(cleanup, response.ID, client.ContainerInspectOptions{})
		if err == nil && current.Container.ID == response.ID && current.Container.Config != nil && current.Container.Config.Labels[probeLabel] == token {
			_, _ = e.client.ContainerRemove(cleanup, response.ID, client.ContainerRemoveOptions{Force: true})
		}
	}()
	if _, err = e.client.ContainerStart(ctx, response.ID, client.ContainerStartOptions{}); err != nil {
		return engineErr(err)
	}
	wait := e.client.ContainerWait(ctx, response.ID, client.ContainerWaitOptions{})
	select {
	case result := <-wait.Result:
		if result.StatusCode == 0 && result.Error == nil {
			return nil
		}
		return ErrUnavailable
	case <-wait.Error:
		return ErrUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
}
