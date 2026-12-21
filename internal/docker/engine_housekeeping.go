package docker

import (
	"context"
	"slices"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/client"
)

func (e *Engine) Image(ctx context.Context, id string) (Item, error) {
	result, err := e.client.ImageInspect(ctx, id)
	if err != nil {
		return Item{}, engineErr(err)
	}
	item := Item{ID: result.ID, Name: result.ID, Created: result.Created, Architecture: result.Architecture, OS: result.Os, SizeBytes: result.Size}
	for _, tag := range result.RepoTags {
		if tag != "" && tag != "<none>:<none>" {
			item.Tags = append(item.Tags, tag)
		}
	}
	for _, digest := range result.RepoDigests {
		if digest != "" && digest != "<none>@<none>" {
			item.Digests = append(item.Digests, digest)
		}
	}
	slices.Sort(item.Tags)
	slices.Sort(item.Digests)
	if len(item.Tags) > 0 {
		item.Name = item.Tags[0]
	}
	if result.Config != nil {
		item.eligible = result.Config.Labels[imageCleanup] == "true"
	}
	return item, nil
}
func (e *Engine) Volume(ctx context.Context, id string) (Item, error) {
	result, err := e.client.VolumeInspect(ctx, id, client.VolumeInspectOptions{})
	if err != nil {
		return Item{}, engineErr(err)
	}
	v := result.Volume
	return Item{ID: v.Name, Name: v.Name, Created: v.CreatedAt, Driver: v.Driver, Scope: v.Scope, identity: v.Labels[volumeIdentity]}, nil
}
func (e *Engine) Network(ctx context.Context, id string) (Item, error) {
	result, err := e.client.NetworkInspect(ctx, id, client.NetworkInspectOptions{})
	if err != nil {
		return Item{}, engineErr(err)
	}
	n := result.Network
	return Item{ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope, Created: n.Created.UTC().Format("2006-01-02T15:04:05Z07:00")}, nil
}
func (e *Engine) Pull(ctx context.Context, ref string) (string, error) {
	stream, err := e.client.ImagePull(ctx, ref, client.ImagePullOptions{})
	if err != nil {
		if errdefs.IsUnauthorized(err) || errdefs.IsPermissionDenied(err) || errdefs.IsInvalidArgument(err) {
			return "", ErrConflict
		}
		return "", engineErr(err)
	}
	defer stream.Close()
	if err := stream.Wait(ctx); err != nil {
		return "", ErrUnavailable
	}
	item, err := e.Image(ctx, ref)
	return item.ID, err
}
func (e *Engine) CreateVolume(ctx context.Context, name, identity string) error {
	result, err := e.client.VolumeCreate(ctx, client.VolumeCreateOptions{Name: name, Driver: "local", Labels: map[string]string{volumeIdentity: identity}})
	if err != nil {
		return engineErr(err)
	}
	if result.Volume.Name != name || result.Volume.Labels[volumeIdentity] != identity {
		return ErrConflict
	}
	return nil
}
func (e *Engine) RemoveImage(ctx context.Context, id string) error {
	image, err := e.Image(ctx, id)
	if err != nil {
		return err
	}
	if image.ID != id || !image.eligible || len(image.Tags) != 0 || len(image.Digests) != 0 {
		return ErrConflict
	}
	_, err = e.client.ImageRemove(ctx, id, client.ImageRemoveOptions{})
	return engineErr(err)
}
func (e *Engine) RemoveVolume(ctx context.Context, id, identity string) error {
	v, err := e.Volume(ctx, id)
	if err != nil {
		return err
	}
	if v.ID != id || identity == "" || v.identity != identity || v.Driver != "local" {
		return ErrConflict
	}
	_, err = e.client.VolumeRemove(ctx, id, client.VolumeRemoveOptions{})
	return engineErr(err)
}
func (e *Engine) DiskUsage(ctx context.Context, volume string) (Usage, error) {
	result, err := e.client.DiskUsage(ctx, client.DiskUsageOptions{BuildCache: volume == "", Volumes: volume != "", Verbose: volume != ""})
	if err != nil {
		return Usage{}, engineErr(err)
	}
	usage := Usage{BuildCacheBytes: result.BuildCache.TotalSize, ReclaimableCacheBytes: result.BuildCache.Reclaimable}
	if volume != "" {
		for _, v := range result.Volumes.Items {
			if v.Name == volume && v.UsageData != nil && v.UsageData.Size >= 0 {
				size := v.UsageData.Size
				usage.VolumeBytes = &size
				break
			}
		}
	}
	return usage, nil
}

func (Unavailable) Image(context.Context, string) (Item, error)        { return Item{}, ErrUnavailable }
func (Unavailable) Volume(context.Context, string) (Item, error)       { return Item{}, ErrUnavailable }
func (Unavailable) Network(context.Context, string) (Item, error)      { return Item{}, ErrUnavailable }
func (Unavailable) Pull(context.Context, string) (string, error)       { return "", ErrUnavailable }
func (Unavailable) CreateVolume(context.Context, string, string) error { return ErrUnavailable }
func (Unavailable) RemoveImage(context.Context, string) error          { return ErrUnavailable }
func (Unavailable) RemoveVolume(context.Context, string, string) error { return ErrUnavailable }
func (Unavailable) DiskUsage(context.Context, string) (Usage, error)   { return Usage{}, ErrUnavailable }
