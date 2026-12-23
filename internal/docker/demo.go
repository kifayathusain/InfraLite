package docker

import (
	"context"
	"sort"
	"strings"
	"sync"
)

const demoContainer = "1111111111111111111111111111111111111111111111111111111111111111"

type Demo struct {
	mu         sync.Mutex
	containers map[string]Container
	images     map[string]Item
	volumes    map[string]Item
	networks   map[string]Item
}

func NewDemo() *Demo {
	imageID := "sha256:" + strings.Repeat("a", 64)
	netID := strings.Repeat("b", 64)
	spareNetwork := strings.Repeat("c", 64)
	dangling := "sha256:" + strings.Repeat("d", 64)
	sentinel := strings.Repeat("2", 64)
	self := strings.Repeat("3", 64)
	external := strings.Repeat("4", 64)
	return &Demo{
		containers: map[string]Container{
			external:      {ID: external, Name: "external-echo", State: "exited", Image: "demo/echo:1", ImageID: imageID, Health: "none", Ownership: "discovered", RestartPolicy: "no", LogDriver: "json-file", Mounts: []Mount{}, NetworkIDs: []string{netID}},
			demoContainer: {ID: demoContainer, Name: "demo-echo", State: "exited", Image: "demo/echo:1", ImageID: imageID, Health: "none", Ownership: "managed", RestartPolicy: "no", LogDriver: "json-file", Mounts: []Mount{{Type: "volume", Name: "demo-data", Destination: "/data", Writable: true}}, NetworkIDs: []string{netID}, eligible: true},
			sentinel:      {ID: sentinel, Name: "external-sentinel", State: "running", Image: "demo/echo:1", ImageID: imageID, Health: "healthy", Ownership: "discovered", ComposeProject: "fixture", ComposeService: "sentinel", Mounts: []Mount{}, NetworkIDs: []string{netID}, RestartPolicy: "unless-stopped", LogDriver: "json-file"},
			self:          {ID: self, Name: "infralite", State: "running", Image: "demo/echo:1", ImageID: imageID, Health: "none", Ownership: "self", Mounts: []Mount{}, NetworkIDs: []string{}},
		},
		images:   map[string]Item{imageID: {ID: imageID, Name: "demo/echo:1", Tags: []string{"demo/echo:1"}, SizeBytes: 3 << 20}, dangling: {ID: dangling, Name: dangling, eligible: true, SizeBytes: 1 << 20}},
		volumes:  map[string]Item{"demo-data": {ID: "demo-data", Name: "demo-data", Driver: "local", Created: "2026-01-01T00:00:00Z"}},
		networks: map[string]Item{netID: {ID: netID, Name: "demo-bridge", Driver: "bridge", Scope: "local", Created: "2026-01-01T00:00:00Z"}, spareNetwork: {ID: spareNetwork, Name: "demo-private", Driver: "bridge", Scope: "local"}},
	}
}

func values[T interface{ Key() string }](m map[string]T) []T {
	result := make([]T, 0, len(m))
	for _, item := range m {
		result = append(result, item)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key() < result[j].Key() })
	return result
}
func (d *Demo) Containers(context.Context) ([]Container, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return values(d.containers), nil
}
func (d *Demo) Container(_ context.Context, id string) (Container, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	item, ok := d.containers[id]
	if !ok {
		return item, ErrMissing
	}
	return item, nil
}
func (d *Demo) Images(context.Context) ([]Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return values(d.images), nil
}
func (d *Demo) Volumes(context.Context) ([]Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return values(d.volumes), nil
}
func (d *Demo) Networks(context.Context) ([]Item, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return values(d.networks), nil
}
