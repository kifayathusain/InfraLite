package docker

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/distribution/reference"
	"github.com/moby/moby/api/types/registry"
	"github.com/moby/moby/client"
	oci "github.com/opencontainers/image-spec/specs-go/v1"
)

func (e *Engine) ImagePlatform(ctx context.Context) (oci.Platform, error) {
	result, err := e.client.Info(ctx, client.InfoOptions{})
	if err != nil {
		return oci.Platform{}, engineErr(err)
	}
	arch := result.Info.Architecture
	switch arch {
	case "x86_64":
		arch = "amd64"
	case "aarch64":
		arch = "arm64"
	}
	return oci.Platform{OS: result.Info.OSType, Architecture: arch}, nil
}
func (e *Engine) PullPinned(ctx context.Context, ref, host, user, password string, p oci.Platform) (string, error) {
	parsed, err := reference.ParseNormalizedNamed(ref)
	if err != nil || reference.Domain(parsed) != host {
		return "", ErrConflict
	}
	if _, ok := parsed.(reference.Canonical); !ok {
		return "", ErrConflict
	}
	opt := client.ImagePullOptions{Platforms: []oci.Platform{p}}
	if user != "" {
		authHost := host
		if host == "docker.io" {
			authHost = "https://index.docker.io/v1/"
		}
		raw, err := json.Marshal(registry.AuthConfig{ServerAddress: authHost, Username: user, Password: password})
		if err != nil {
			return "", ErrConflict
		}
		opt.RegistryAuth = base64.URLEncoding.EncodeToString(raw)
		clear(raw)
	}
	response, err := e.client.ImagePull(ctx, ref, opt)
	if err != nil {
		if errdefs.IsUnauthorized(err) || errdefs.IsPermissionDenied(err) {
			return "", ErrConflict
		}
		return "", engineErr(err)
	}
	defer response.Close()
	if err = response.Wait(ctx); err != nil {
		return "", ErrUnavailable
	}
	item, err := e.Image(ctx, ref)
	return item.ID, err
}
func (d *Demo) ImagePlatform(context.Context) (oci.Platform, error) {
	return oci.Platform{OS: "linux", Architecture: "amd64"}, nil
}
func (d *Demo) PullPinned(ctx context.Context, ref, _, _, _ string, p oci.Platform) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	_, id, ok := strings.Cut(ref, "@")
	if !ok {
		return "", ErrConflict
	}
	d.images[id] = Item{ID: id, Name: ref, Digests: []string{ref}, OS: p.OS, Architecture: p.Architecture}
	return id, nil
}
func (Unavailable) ImagePlatform(context.Context) (oci.Platform, error) {
	return oci.Platform{}, ErrUnavailable
}
func (Unavailable) PullPinned(context.Context, string, string, string, string, oci.Platform) (string, error) {
	return "", ErrUnavailable
}
