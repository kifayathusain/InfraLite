package docker

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

const selfLabel = "io.infralite.self"
const eligibleLabel = "io.infralite.manageable"

type Engine struct {
	probeImage string
	client     *client.Client
	self       string
}

var localPipe = regexp.MustCompile(`^npipe:////\./pipe/[A-Za-z0-9_.-]+$`)
var composeLabel = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,126}$")

func NewEngine(socket, self string) (*Engine, error) {
	address := socket
	if strings.HasPrefix(socket, "/") && !strings.HasPrefix(socket, "//") {
		address = "unix://" + socket
	} else if !localPipe.MatchString(socket) {
		return nil, errors.New("INFRALITE_DOCKER_SOCKET must be an absolute Unix socket path or a local Windows named pipe")
	}
	cli, err := client.New(client.WithHost(address), client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, err
	}
	return &Engine{client: cli, self: self}, nil
}
func (e *Engine) Close() error { return e.client.Close() }
func engineErr(err error) error {
	if err == nil {
		return nil
	}
	if errdefs.IsNotFound(err) {
		return ErrMissing
	}
	if errdefs.IsConflict(err) {
		return ErrConflict
	}
	return ErrUnavailable
}

func (e *Engine) identity(item *Container, labels map[string]string) {
	item.Ownership = "discovered"
	if labels[selfLabel] == "true" || (len(e.self) >= 12 && strings.HasPrefix(item.ID, e.self)) || (e.self != "" && item.Name == e.self) {
		item.Ownership = "self"
	}
	item.composeOwned = labels["com.docker.compose.project"] != "" || labels["com.docker.compose.service"] != ""
	if value := labels["com.docker.compose.project"]; composeLabel.MatchString(value) {
		item.ComposeProject = value
	}
	if value := labels["com.docker.compose.service"]; composeLabel.MatchString(value) {
		item.ComposeService = value
	}
	item.eligible = labels[eligibleLabel] == "true"
	if (labels[appLabel] != "" || labels[deploymentLabel] != "") && item.Ownership != "self" {
		item.Ownership = "application"
		item.appID, item.deploymentID = labels[appLabel], labels[deploymentLabel]
		if containerID.MatchString(item.appID) {
			item.AppID = item.appID
		}
		item.eligible = false
	}
}
func networksOf(settings map[string]string) []string {
	ids := make([]string, 0, len(settings))
	for _, id := range settings {
		if id != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
func mountsOf(mounts []container.MountPoint) []Mount {
	result := make([]Mount, 0, len(mounts))
	for _, m := range mounts {
		source := ""
		if m.Type == "bind" {
			source = digest(m.Source)
		}
		result = append(result, Mount{Type: string(m.Type), Name: m.Name, sourceID: source, Destination: m.Destination, Writable: m.RW})
	}
	return result
}
func (e *Engine) Containers(ctx context.Context) ([]Container, error) {
	reply, err := e.client.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, engineErr(err)
	}
	result := make([]Container, 0, len(reply.Items))
	for _, c := range reply.Items {
		var name string
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		item := Container{ID: c.ID, Name: name, Image: c.Image, ImageID: c.ImageID, State: string(c.State), Health: "none", Mounts: mountsOf(c.Mounts)}
		item.Status = c.Status
		for _, p := range c.Ports {
			value := fmt.Sprintf("%d/%s", p.PrivatePort, p.Type)
			if p.PublicPort != 0 {
				value = fmt.Sprintf("%s:%d → %s", p.IP, p.PublicPort, value)
			}
			item.Ports = append(item.Ports, value)
		}
		for _, health := range []string{"healthy", "unhealthy", "starting"} {
			if strings.Contains(c.Status, "("+health+")") || (health == "starting" && strings.Contains(c.Status, "(health: starting)")) {
				item.Health = health
			}
		}
		networks := map[string]string{}
		if c.NetworkSettings != nil {
			for name, endpoint := range c.NetworkSettings.Networks {
				if endpoint != nil {
					networks[name] = endpoint.NetworkID
				}
			}
		}
		item.NetworkIDs = networksOf(networks)
		e.identity(&item, c.Labels)
		result = append(result, item)
	}
	return result, nil
}
func (e *Engine) Container(ctx context.Context, id string) (Container, error) {
	reply, err := e.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return Container{}, engineErr(err)
	}
	c := reply.Container
	item := Container{ID: c.ID, Name: strings.TrimPrefix(c.Name, "/"), ImageID: c.Image, Health: "none", Mounts: mountsOf(c.Mounts)}
	if c.State != nil {
		item.State = string(c.State.Status)
		item.StartedAt = c.State.StartedAt
		if c.State.Health != nil {
			item.Health = string(c.State.Health.Status)
		}
	}
	var labels map[string]string
	if c.Config != nil {
		item.Image = c.Config.Image
		labels = c.Config.Labels
	}
	if c.HostConfig != nil {
		item.RestartPolicy = string(c.HostConfig.RestartPolicy.Name)
		item.RestartRetries = c.HostConfig.RestartPolicy.MaximumRetryCount
		item.MemoryBytes = c.HostConfig.Memory
		item.memorySwap = c.HostConfig.MemorySwap
		item.NanoCPUs = c.HostConfig.NanoCPUs
		item.LogDriver = c.HostConfig.LogConfig.Type
		for port, bindings := range c.HostConfig.PortBindings {
			for _, binding := range bindings {
				item.Ports = append(item.Ports, fmt.Sprintf("%s:%s → %s", binding.HostIP, binding.HostPort, port))
			}
		}
		sort.Strings(item.Ports)
	}
	networks := map[string]string{}
	if c.NetworkSettings != nil {
		for name, endpoint := range c.NetworkSettings.Networks {
			if endpoint != nil {
				networks[name] = endpoint.NetworkID
			}
		}
	}
	item.NetworkIDs = networksOf(networks)
	e.identity(&item, labels)
	return item, nil
}
func (e *Engine) Images(ctx context.Context) ([]Item, error) {
	reply, err := e.client.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return nil, engineErr(err)
	}
	result := make([]Item, 0, len(reply.Items))
	for _, i := range reply.Items {
		item := Item{ID: i.ID, Name: i.ID, SizeBytes: i.Size, Tags: i.RepoTags, Digests: i.RepoDigests}
		if len(i.RepoTags) > 0 {
			item.Name = i.RepoTags[0]
		}
		result = append(result, item)
	}
	return result, nil
}
func (e *Engine) Networks(ctx context.Context) ([]Item, error) {
	reply, err := e.client.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return nil, engineErr(err)
	}
	result := make([]Item, 0, len(reply.Items))
	for _, n := range reply.Items {
		result = append(result, Item{ID: n.ID, Name: n.Name, Driver: n.Driver, Created: n.Created.UTC().Format("2006-01-02T15:04:05Z07:00")})
	}
	return result, nil
}
func (e *Engine) Volumes(ctx context.Context) ([]Item, error) {
	reply, err := e.client.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return nil, engineErr(err)
	}
	result := make([]Item, 0, len(reply.Items))
	for _, v := range reply.Items {
		result = append(result, Item{ID: v.Name, Name: v.Name, Driver: v.Driver, Created: v.CreatedAt})
	}
	return result, nil
}

func (e *Engine) Connection(ctx context.Context) (EngineConnection, error) {
	info, err := e.client.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return EngineConnection{}, engineErr(err)
	}
	return EngineConnection{Version: info.Version, OS: info.Os, Architecture: info.Arch}, nil
}
