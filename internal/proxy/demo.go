package proxy

import (
	"context"
	"encoding/json"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"github.com/kifayathusain/InfraLite/internal/docker"
)

type demoInventory interface {
	Container(context.Context, string) (docker.Container, error)
	Networks(context.Context) ([]docker.Item, error)
}
type DemoRuntime struct {
	dir       string
	inventory demoInventory
	mu        sync.Mutex
	live      []byte
}

const demoMount = "/etc/caddy"

func NewDemoRuntime(dir string, inventory demoInventory) *DemoRuntime {
	return &DemoRuntime{dir: dir, inventory: inventory}
}
func (d *DemoRuntime) Inspect(ctx context.Context) (docker.CaddyTarget, error) {
	networks, err := d.inventory.Networks(ctx)
	if err != nil {
		return docker.CaddyTarget{}, err
	}
	t := docker.CaddyTarget{ID: strings.Repeat("e", 64), Name: "demo-caddy", Config: demoMount + "/Caddyfile", MountSource: filepath.ToSlash(d.dir), MountDestination: demoMount, Explicit: true, Networks: []string{}}
	for _, n := range networks {
		if n.Driver == "bridge" {
			t.Networks = append(t.Networks, n.ID)
		}
	}
	return t, nil
}
func (*DemoRuntime) Version(context.Context, docker.CaddyTarget) (string, error) {
	return "v2.10.0-demo", nil
}
func (d *DemoRuntime) local(name string) (string, string, error) {
	rel, ok := strings.CutPrefix(name, demoMount+"/")
	if !ok || path.Clean(rel) != rel {
		return "", "", ErrUnsafe
	}
	dir := d.dir
	if segment, rest, cut := strings.Cut(rel, "/"); cut && strings.HasPrefix(segment, ".infralite-stage-") {
		if safeStageName(segment) == "" {
			return "", "", ErrUnsafe
		}
		dir = filepath.Join(dir, segment)
		rel = rest
	}
	if !relPath(rel) {
		return "", "", ErrUnsafe
	}
	return dir, rel, nil
}
func (d *DemoRuntime) Read(_ context.Context, _ docker.CaddyTarget, p string) ([]byte, error) {
	dir, rel, err := d.local(p)
	if err != nil {
		return nil, err
	}
	return readLocal(dir, rel)
}
func (d *DemoRuntime) Adapt(_ context.Context, _ docker.CaddyTarget, p string) ([]byte, error) {
	dir, main, err := d.local(p)
	if err != nil {
		return nil, err
	}
	data, err := collect(dir, main)
	if err != nil {
		return nil, err
	}
	matches := []map[string][]string{}
	for _, b := range viewRoutes(data) {
		names := make([]string, 0, len(b.Addresses))
		for _, a := range b.Addresses {
			names = append(names, domainFrom(a))
		}
		matches = append(matches, map[string][]string{"host": names})
	}
	return json.Marshal(map[string]any{"fixtureHash": fingerprint(data.files), "apps": map[string]any{"http": map[string]any{"servers": map[string]any{"demo": map[string]any{"routes": []any{map[string]any{"match": matches}}}}}}})
}
func (d *DemoRuntime) Live(ctx context.Context, t docker.CaddyTarget) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.live == nil {
		value, err := d.Adapt(ctx, t, t.Config)
		if err != nil {
			return nil, err
		}
		d.live = value
	}
	return d.live, nil
}
func (d *DemoRuntime) Validate(ctx context.Context, t docker.CaddyTarget, p string) error {
	_, err := d.Adapt(ctx, t, p)
	return err
}
func (d *DemoRuntime) Reload(ctx context.Context, t docker.CaddyTarget, p string) error {
	value, err := d.Adapt(ctx, t, p)
	if err != nil {
		return err
	}
	d.mu.Lock()
	d.live = value
	d.mu.Unlock()
	return nil
}
func (*DemoRuntime) Logs(context.Context, docker.CaddyTarget) ([]map[string]string, error) {
	return []map[string]string{{"level": "info", "logger": "http"}}, nil
}
func (d *DemoRuntime) Upstream(ctx context.Context, t docker.CaddyTarget, id string) (string, error) {
	c, err := d.inventory.Container(ctx, id)
	if err != nil || c.State != "running" || c.Ownership == "self" {
		return "", ErrInvalid
	}
	for _, a := range c.NetworkIDs {
		for _, b := range t.Networks {
			if a == b {
				return c.Name, nil
			}
		}
	}
	return "", ErrInvalid
}
func (*DemoRuntime) Probe(_ context.Context, host, _, _, _ string) (bool, error) {
	if host == "probe-failure.test" {
		return false, ErrUnavailable
	}
	return false, nil
}
