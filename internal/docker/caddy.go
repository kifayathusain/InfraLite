package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/moby/moby/client"
)

type CaddyTarget struct {
	Health           string   `json:"health"`
	ID               string   `json:"id"`
	Name             string   `json:"name"`
	Config           string   `json:"config,omitempty"`
	MountDestination string   `json:"mountDestination,omitempty"`
	MountSource      string   `json:"-"`
	Networks         []string `json:"networks"`
	Explicit         bool     `json:"explicit"`
	FileBind         bool     `json:"fileBind"`
	APIOnly          bool     `json:"apiOnly"`
	AdminPublished   bool     `json:"adminPublished"`
}
type Caddy struct {
	engine   *Engine
	selector string
}

func (e *Engine) Caddy(selector string) *Caddy { return &Caddy{engine: e, selector: selector} }

var caddyPath = regexp.MustCompile(`^/[A-Za-z0-9._/-]{1,300}$`)

func (c *Caddy) OperatorSelected() bool { return c.selector != "" }

func (c *Caddy) Candidates(ctx context.Context) ([]Item, error) {
	items, err := c.engine.Containers(ctx)
	if err != nil {
		return nil, err
	}
	out := []Item{}
	for _, item := range items {
		image := strings.TrimPrefix(strings.TrimPrefix(item.Image, "docker.io/"), "library/")
		if item.State == "running" && item.Ownership != "self" && (image == "caddy" || strings.HasPrefix(image, "caddy:") || strings.HasPrefix(image, "caddy@")) {
			out = append(out, Item{ID: item.ID, Name: item.Name})
		}
	}
	return out, nil
}
func (c *Caddy) Inspect(ctx context.Context) (CaddyTarget, error) {
	return c.InspectCandidate(ctx, "")
}
func (c *Caddy) InspectCandidate(ctx context.Context, id string) (CaddyTarget, error) {
	selectName := c.selector
	if selectName == "" {
		items, err := c.Candidates(ctx)
		if err != nil {
			return CaddyTarget{}, err
		}
		for _, item := range items {
			if id != "" && item.ID != id {
				continue
			}
			if selectName != "" {
				return CaddyTarget{}, ErrConflict
			}
			selectName = item.ID
		}
	}
	if selectName == "" {
		return CaddyTarget{}, ErrMissing
	}
	info, err := c.engine.client.ContainerInspect(ctx, selectName, client.ContainerInspectOptions{})
	if err != nil {
		return CaddyTarget{}, engineErr(err)
	}
	v := info.Container
	if v.Config == nil || v.State == nil || !v.State.Running || v.Config.Labels[selfLabel] == "true" || !containerID.MatchString(v.ID) {
		return CaddyTarget{}, ErrConflict
	}
	t := CaddyTarget{ID: v.ID, Name: strings.TrimPrefix(v.Name, "/"), Explicit: c.selector != "", APIOnly: true, Networks: []string{}}
	t.Health = "unchecked"
	if v.State != nil && v.State.Health != nil {
		t.Health = string(v.State.Health.Status)
	}
	if path.Base(v.Path) == "caddy" && len(v.Args) > 0 && v.Args[0] == "run" {
		var adapter string
		resume := false
		for i, arg := range v.Args {
			switch arg {
			case "--resume":
				resume = true
			case "--config", "-c":
				if i+1 < len(v.Args) {
					t.Config = v.Args[i+1]
				}
			case "--adapter", "-a":
				if i+1 < len(v.Args) {
					adapter = v.Args[i+1]
				}
			default:
				if x, ok := strings.CutPrefix(arg, "--config="); ok {
					t.Config = x
				}
				if x, ok := strings.CutPrefix(arg, "--adapter="); ok {
					adapter = x
				}
				if strings.HasPrefix(arg, "--resume=") {
					resume = true
				}
			}
		}
		if !resume && caddyPath.MatchString(t.Config) && path.Clean(t.Config) == t.Config && (adapter == "caddyfile" || adapter == "" && (strings.HasPrefix(path.Base(t.Config), "Caddyfile") || strings.HasSuffix(t.Config, ".caddyfile"))) {
			t.APIOnly = false
		}
	}
	if v.NetworkSettings != nil {
		routes := map[string]string{}
		for name, n := range v.NetworkSettings.Networks {
			if n != nil {
				routes[name] = n.NetworkID
			}
		}
		t.Networks = networksOf(routes)
	}
	if v.HostConfig != nil {
		for port, bindings := range v.HostConfig.PortBindings {
			if port.String() == "2019/tcp" && len(bindings) > 0 {
				t.AdminPublished = true
			}
		}
		if v.HostConfig.NetworkMode.IsHost() {
			t.AdminPublished = true
		}
	}
	for _, m := range v.Mounts {
		if m.Type != "bind" {
			continue
		}
		if m.Destination == t.Config {
			t.FileBind = true
			t.MountDestination = m.Destination
			t.MountSource = m.Source
			break
		}
		if strings.HasPrefix(t.Config, strings.TrimSuffix(m.Destination, "/")+"/") && len(m.Destination) > len(t.MountDestination) {
			t.MountDestination, t.MountSource = m.Destination, m.Source
		}
	}
	return t, nil
}
func (c *Caddy) exec(ctx context.Context, id string, limit int64, args ...string) ([]byte, error) {
	if !containerID.MatchString(id) {
		return nil, ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	created, err := c.engine.client.ExecCreate(ctx, id, client.ExecCreateOptions{Cmd: args, AttachStdout: true, AttachStderr: true})
	if err != nil {
		return nil, ErrUnavailable
	}
	attached, err := c.engine.client.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, ErrUnavailable
	}
	defer attached.Close()
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	var out bytes.Buffer
	remaining := limit
	for {
		var header [8]byte
		if _, err = io.ReadFull(attached.Reader, header[:]); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, ErrUnavailable
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		if size > remaining {
			return nil, ErrUnavailable
		}
		remaining -= size
		var dest io.Writer = io.Discard
		if header[0] == 1 {
			dest = &out
		}
		if _, err = io.CopyN(dest, attached.Reader, size); err != nil {
			return nil, ErrUnavailable
		}
	}
	result, err := c.engine.client.ExecInspect(ctx, created.ID, client.ExecInspectOptions{})
	if err != nil || result.ContainerID != id || result.Running || result.ExitCode != 0 {
		return nil, ErrUnavailable
	}
	return out.Bytes(), nil
}
func (c *Caddy) Version(ctx context.Context, t CaddyTarget) (string, error) {
	raw, err := c.exec(ctx, t.ID, 4096, "caddy", "version")
	first, _, _ := strings.Cut(strings.TrimSpace(string(raw)), " ")
	if first == "" || !strings.HasPrefix(first, "v2.") {
		return "", ErrUnavailable
	}
	return first, err
}
func (c *Caddy) allowedPath(t CaddyTarget, p string) bool {
	return !t.APIOnly && caddyPath.MatchString(p) && path.Clean(p) == p && (p == t.Config || !t.FileBind && t.MountDestination != "" && strings.HasPrefix(p, t.MountDestination+"/"))
}
func (c *Caddy) Read(ctx context.Context, t CaddyTarget, p string) ([]byte, error) {
	if !c.allowedPath(t, p) {
		return nil, ErrConflict
	}
	return c.exec(ctx, t.ID, 256<<10, "cat", p)
}
func (c *Caddy) Adapt(ctx context.Context, t CaddyTarget, p string) ([]byte, error) {
	if !c.allowedPath(t, p) {
		return nil, ErrConflict
	}
	return c.exec(ctx, t.ID, 2<<20, "caddy", "adapt", "--config", p, "--adapter", "caddyfile")
}
func (c *Caddy) Live(ctx context.Context, t CaddyTarget) ([]byte, error) {
	if t.AdminPublished {
		return nil, ErrConflict
	}
	return c.exec(ctx, t.ID, 2<<20, "wget", "-q", "-T", "3", "-O", "-", "http://127.0.0.1:2019/config/")
}
func (c *Caddy) Logs(ctx context.Context, t CaddyTarget) ([]map[string]string, error) {
	source, err := c.engine.Logs(ctx, t.ID, LogOptions{Tail: 60, Stream: "both"})
	if err != nil {
		return nil, err
	}
	defer source.Body.Close()
	var r io.Reader = source.Body
	if source.Multiplexed {
		r = &dockerFrames{reader: r}
	}
	raw, err := io.ReadAll(io.LimitReader(r, 64<<10))
	if err != nil {
		return nil, err
	}
	output := []map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		var event struct {
			Level  string
			Logger string
		}
		if i := strings.IndexByte(line, '{'); i >= 0 && json.Unmarshal([]byte(line[i:]), &event) == nil {
			switch event.Level {
			case "debug", "info", "warn", "error":
			default:
				event.Level = "unknown"
			}
			logger := "caddy"
			for _, category := range []string{"admin", "http", "tls", "pki"} {
				if event.Logger == category || strings.HasPrefix(event.Logger, category+".") {
					logger = category
				}
			}
			output = append(output, map[string]string{"level": event.Level, "logger": logger})
		}
	}
	return output, nil
}
func (c *Caddy) Upstream(ctx context.Context, t CaddyTarget, id string) (string, error) {
	if !containerID.MatchString(id) || id == t.ID {
		return "", ErrConflict
	}
	info, err := c.engine.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return "", engineErr(err)
	}
	v := info.Container
	if v.ID != id || v.Config == nil || v.Config.Labels[selfLabel] == "true" || v.NetworkSettings == nil || v.State == nil || !v.State.Running {
		return "", ErrConflict
	}
	name := strings.TrimPrefix(v.Name, "/")
	if !composeLabel.MatchString(name) {
		return "", ErrConflict
	}
	for _, ep := range v.NetworkSettings.Networks {
		if ep == nil {
			continue
		}
		for _, shared := range t.Networks {
			if shared == ep.NetworkID {
				n, err := c.engine.Network(ctx, shared)
				if err == nil && n.Driver == "bridge" && n.Scope == "local" && n.Name != "bridge" {
					return name, nil
				}
			}
		}
	}
	return "", ErrConflict
}

func (c *Caddy) Validate(ctx context.Context, t CaddyTarget, p string) error {
	if !c.allowedPath(t, p) {
		return ErrConflict
	}
	_, err := c.exec(ctx, t.ID, 1<<20, "caddy", "validate", "--config", p, "--adapter", "caddyfile")
	return err
}
func (c *Caddy) Reload(ctx context.Context, t CaddyTarget, p string) error {
	if p != t.Config || !t.Explicit || t.FileBind || t.AdminPublished || !c.allowedPath(t, p) {
		return ErrConflict
	}
	_, err := c.exec(ctx, t.ID, 1<<20, "caddy", "reload", "--address", "127.0.0.1:2019", "--config", p, "--adapter", "caddyfile")
	return err
}
