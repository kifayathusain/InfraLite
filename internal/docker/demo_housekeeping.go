package docker

import (
	"context"
	"slices"
	"time"
)

func (d *Demo) Image(_ context.Context, id string) (Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.images[id]
	if !ok {
		for _, candidate := range d.images {
			if slices.Contains(candidate.Tags, id) || slices.Contains(candidate.Digests, id) || candidate.Name == id {
				item = candidate
				ok = true
				break
			}
		}
	}
	if ok && item.OS == "" {
		item.OS = "linux"
		item.Architecture = "amd64"
	}
	if !ok {
		return item, ErrMissing
	}
	return item, nil
}
func (d *Demo) Volume(_ context.Context, id string) (Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.volumes[id]
	if !ok {
		return item, ErrMissing
	}
	return item, nil
}
func (d *Demo) Network(_ context.Context, id string) (Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.networks[id]
	if !ok {
		return item, ErrMissing
	}
	return item, nil
}
func (d *Demo) Pull(_ context.Context, ref string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := "sha256:" + digest(ref)
	d.images[id] = Item{ID: id, Name: ref, Tags: []string{ref}, SizeBytes: 2 << 20}
	return id, nil
}
func (d *Demo) CreateVolume(_ context.Context, name, identity string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.volumes[name]; ok {
		return ErrConflict
	}
	d.volumes[name] = Item{ID: name, Name: name, Driver: "local", Scope: "local", identity: identity, Created: time.Now().UTC().Format(time.RFC3339Nano)}
	return nil
}
func (d *Demo) RemoveImage(_ context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.images[id]
	if !ok {
		for _, candidate := range d.images {
			if slices.Contains(candidate.Tags, id) || slices.Contains(candidate.Digests, id) || candidate.Name == id {
				item = candidate
				ok = true
				break
			}
		}
	}
	if ok && item.OS == "" {
		item.OS = "linux"
		item.Architecture = "amd64"
	}
	if !ok {
		return ErrMissing
	}
	if !item.eligible || len(item.Tags) > 0 || len(item.Digests) > 0 {
		return ErrConflict
	}
	for _, c := range d.containers {
		if c.ImageID == id {
			return ErrConflict
		}
	}
	delete(d.images, id)
	return nil
}
func (d *Demo) RemoveVolume(_ context.Context, name, identity string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	volume, ok := d.volumes[name]
	if !ok {
		return ErrMissing
	}
	if volume.identity != identity {
		return ErrConflict
	}
	for _, c := range d.containers {
		if slices.ContainsFunc(c.Mounts, func(m Mount) bool { return m.Type == "volume" && m.Name == name }) {
			return ErrConflict
		}
	}
	delete(d.volumes, name)
	return nil
}
func (d *Demo) DiskUsage(_ context.Context, volume string) (Usage, error) {
	if volume != "" {
		size := int64(0)
		return Usage{VolumeBytes: &size}, nil
	}
	return Usage{BuildCacheBytes: 2 << 20, ReclaimableCacheBytes: 1 << 20}, nil
}
