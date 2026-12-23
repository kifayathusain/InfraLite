package docker

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

const appLabel = "io.infralite.application"
const deploymentLabel = "io.infralite.deployment"

type Workload struct {
	AppID, DeploymentID, Name, Alias, ImageID, NetworkID string
	InternalPort, HostPort                               int
	RestartPolicy                                        string
	MemoryBytes, NanoCPUs                                int64
	Environment                                          []string
	HealthPath                                           string
	HealthTimeout                                        int
	Mounts                                               []WorkloadMount
}
type WorkloadMount struct {
	Type, Source, Target string
	ReadOnly             bool
}
type WorkloadIdentity struct {
	AppID, DeploymentID, ContainerID string
}
type WorkloadView struct {
	Running bool
	ImageID string
}

func (e *Engine) CreateWorkload(ctx context.Context, w Workload) (string, error) {
	actual, err := e.Network(ctx, w.NetworkID)
	if err != nil {
		return "", err
	}
	if actual.ID != w.NetworkID || actual.Driver != "bridge" || actual.Scope != "local" || actual.Name == "bridge" {
		return "", ErrConflict
	}
	if !imageID.MatchString(w.ImageID) {
		return "", ErrConflict
	}
	port := network.MustParsePort(strconv.Itoa(w.InternalPort) + "/tcp")
	cfg := &container.Config{Image: w.ImageID, Env: w.Environment, Labels: map[string]string{appLabel: w.AppID, deploymentLabel: w.DeploymentID}, ExposedPorts: network.PortSet{port: {}}}
	if w.HealthPath != "" {
		cfg.Healthcheck = &container.HealthConfig{
			Test:     []string{"CMD", "wget", "-q", "-O", "/dev/null", "-T", strconv.Itoa(w.HealthTimeout), "http://127.0.0.1:" + strconv.Itoa(w.InternalPort) + w.HealthPath},
			Interval: 30 * time.Second, Timeout: time.Duration(w.HealthTimeout) * time.Second, Retries: 3, StartPeriod: 10 * time.Second,
		}
	}
	host := &container.HostConfig{NetworkMode: container.NetworkMode(w.NetworkID), RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyMode(w.RestartPolicy)}, Resources: container.Resources{Memory: w.MemoryBytes, NanoCPUs: w.NanoCPUs}}
	if w.HostPort > 0 {
		host.PortBindings = network.PortMap{port: {{HostIP: netip.MustParseAddr("127.0.0.1"), HostPort: strconv.Itoa(w.HostPort)}}}
	}
	for _, m := range w.Mounts {
		host.Mounts = append(host.Mounts, mount.Mount{Type: mount.Type(m.Type), Source: m.Source, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	endpoint := &network.EndpointSettings{Aliases: []string{w.Alias}}
	result, err := e.client.ContainerCreate(ctx, client.ContainerCreateOptions{Name: w.Name, Config: cfg, HostConfig: host, NetworkingConfig: &network.NetworkingConfig{EndpointsConfig: map[string]*network.EndpointSettings{w.NetworkID: endpoint}}})
	if err != nil {
		return "", engineErr(err)
	}
	return result.ID, nil
}
func (e *Engine) inspectWorkload(ctx context.Context, id WorkloadIdentity) (container.InspectResponse, error) {
	if !containerID.MatchString(id.ContainerID) {
		return container.InspectResponse{}, ErrConflict
	}
	reply, err := e.client.ContainerInspect(ctx, id.ContainerID, client.ContainerInspectOptions{})
	if err != nil {
		return container.InspectResponse{}, engineErr(err)
	}
	v := reply.Container
	if v.ID != id.ContainerID || v.Config == nil || v.Config.Labels[appLabel] != id.AppID || v.Config.Labels[deploymentLabel] != id.DeploymentID || v.Config.Labels[selfLabel] == "true" || strings.HasPrefix(v.ID, e.self) && len(e.self) >= 12 {
		return container.InspectResponse{}, ErrConflict
	}
	return v, nil
}
func (e *Engine) Workload(ctx context.Context, id WorkloadIdentity) (WorkloadView, error) {
	v, err := e.inspectWorkload(ctx, id)
	if err != nil {
		return WorkloadView{}, err
	}
	return WorkloadView{Running: v.State != nil && v.State.Running, ImageID: v.Image}, nil
}
func (e *Engine) ChangeWorkload(ctx context.Context, id WorkloadIdentity, action string) error {
	v, err := e.inspectWorkload(ctx, id)
	if err != nil {
		return err
	}
	running := v.State != nil && v.State.Running
	switch action {
	case "start":
		if running {
			return nil
		}
		_, err = e.client.ContainerStart(ctx, v.ID, client.ContainerStartOptions{})
	case "stop":
		if !running {
			return nil
		}
		timeout := 10
		_, err = e.client.ContainerStop(ctx, v.ID, client.ContainerStopOptions{Timeout: &timeout})
	case "remove":
		if running {
			return ErrConflict
		}
		_, err = e.client.ContainerRemove(ctx, v.ID, client.ContainerRemoveOptions{})
	default:
		return ErrConflict
	}
	return engineErr(err)
}
func (e *Engine) ProbeWorkload(ctx context.Context, id WorkloadIdentity, netID string, port int, path string) error {
	v, err := e.inspectWorkload(ctx, id)
	if err != nil {
		return err
	}
	if v.State == nil || !v.State.Running || v.NetworkSettings == nil {
		return ErrUnavailable
	}
	for _, endpoint := range v.NetworkSettings.Networks {
		if endpoint != nil && endpoint.NetworkID == netID {
			if image := e.readinessImage(ctx); image != "" {
				probe, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				return e.networkProbe(probe, image, netID, endpoint.IPAddress, port, path)
			}
			return ProbeHTTP(ctx, endpoint.IPAddress.String(), port, path)
		}
	}
	return ErrConflict
}
func ProbeHTTP(ctx context.Context, addr string, port int, path string) error {
	ip, err := netip.ParseAddr(addr)
	if err != nil || ip.IsUnspecified() || ip.IsMulticast() || port < 1 || port > 65535 || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ErrConflict
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(addr, strconv.Itoa(port))+path, nil)
	if err != nil {
		return ErrConflict
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer transport.CloseIdleConnections()
	result, err := client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer result.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(result.Body, 4096))
	if result.StatusCode < 200 || result.StatusCode >= 300 {
		return errors.New("readiness probe returned a non-success status")
	}
	return nil
}
func (Unavailable) CreateWorkload(context.Context, Workload) (string, error) {
	return "", ErrUnavailable
}
func (Unavailable) Workload(context.Context, WorkloadIdentity) (WorkloadView, error) {
	return WorkloadView{}, ErrUnavailable
}
func (Unavailable) ChangeWorkload(context.Context, WorkloadIdentity, string) error {
	return ErrUnavailable
}
func (Unavailable) ProbeWorkload(context.Context, WorkloadIdentity, string, int, string) error {
	return ErrUnavailable
}
func (d *Demo) CreateWorkload(_ context.Context, w Workload) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := w.DeploymentID
	if _, ok := d.containers[id]; ok {
		return "", ErrConflict
	}
	if _, ok := d.images[w.ImageID]; !ok {
		return "", ErrMissing
	}
	if _, ok := d.networks[w.NetworkID]; !ok {
		return "", ErrMissing
	}
	mounts := make([]Mount, 0, len(w.Mounts))
	for _, m := range w.Mounts {
		mount := Mount{Type: m.Type, Destination: m.Target, Writable: !m.ReadOnly}
		if m.Type == "bind" {
			mount.sourceID = digest(m.Source)
		} else {
			mount.Name = m.Source
		}
		mounts = append(mounts, mount)
	}
	d.containers[id] = Container{ID: id, Name: w.Name, State: "created", Image: w.ImageID, ImageID: w.ImageID, Ownership: "application", NetworkIDs: []string{w.NetworkID}, Mounts: mounts, RestartPolicy: w.RestartPolicy, MemoryBytes: w.MemoryBytes, NanoCPUs: w.NanoCPUs, appID: w.AppID, AppID: w.AppID, deploymentID: w.DeploymentID, Health: "none"}
	return id, nil
}
func (d *Demo) Workload(_ context.Context, id WorkloadIdentity) (WorkloadView, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.containers[id.ContainerID]
	if !ok {
		return WorkloadView{}, ErrMissing
	}
	if c.appID != id.AppID || id.DeploymentID != id.ContainerID {
		return WorkloadView{}, ErrConflict
	}
	return WorkloadView{Running: c.State == "running", ImageID: c.ImageID}, nil
}
func (d *Demo) ChangeWorkload(_ context.Context, id WorkloadIdentity, action string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.containers[id.ContainerID]
	if !ok {
		return ErrMissing
	}
	if c.appID != id.AppID || id.DeploymentID != id.ContainerID {
		return ErrConflict
	}
	switch action {
	case "start":
		c.State = "running"
	case "stop":
		c.State = "exited"
	case "remove":
		if c.State == "running" {
			return ErrConflict
		}
		delete(d.containers, id.ContainerID)
		return nil
	default:
		return ErrConflict
	}
	d.containers[id.ContainerID] = c
	return nil
}
func (d *Demo) ProbeWorkload(ctx context.Context, id WorkloadIdentity, _ string, _ int, path string) error {
	c, err := d.Workload(ctx, id)
	if err != nil {
		return err
	}
	if !c.Running || path == "/unhealthy" {
		return ErrUnavailable
	}
	return nil
}

func (e *Engine) SetWorkloadRestart(ctx context.Context, id WorkloadIdentity, policy string) error {
	if _, err := e.inspectWorkload(ctx, id); err != nil {
		return err
	}
	_, err := e.client.ContainerUpdate(ctx, id.ContainerID, client.ContainerUpdateOptions{RestartPolicy: &container.RestartPolicy{Name: container.RestartPolicyMode(policy)}})
	return engineErr(err)
}
func (e *Engine) SetWorkloadAlias(ctx context.Context, id WorkloadIdentity, netID, alias string) error {
	current, err := e.inspectWorkload(ctx, id)
	if err != nil {
		return err
	}
	if current.NetworkSettings == nil {
		return ErrConflict
	}
	found := false
	for _, endpoint := range current.NetworkSettings.Networks {
		if endpoint != nil && endpoint.NetworkID == netID {
			found = true
			break
		}
	}
	if !found {
		return ErrConflict
	}
	if _, err = e.client.NetworkDisconnect(ctx, netID, client.NetworkDisconnectOptions{Container: id.ContainerID}); err != nil {
		return engineErr(err)
	}
	_, err = e.client.NetworkConnect(ctx, netID, client.NetworkConnectOptions{Container: id.ContainerID, EndpointConfig: &network.EndpointSettings{Aliases: []string{alias}}})
	return engineErr(err)
}
func (d *Demo) SetWorkloadRestart(_ context.Context, id WorkloadIdentity, policy string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.containers[id.ContainerID]
	if !ok || c.appID != id.AppID || id.DeploymentID != id.ContainerID {
		return ErrConflict
	}
	c.RestartPolicy = policy
	d.containers[id.ContainerID] = c
	return nil
}
func (d *Demo) SetWorkloadAlias(ctx context.Context, id WorkloadIdentity, _, _ string) error {
	_, err := d.Workload(ctx, id)
	return err
}
func (Unavailable) SetWorkloadRestart(context.Context, WorkloadIdentity, string) error {
	return ErrUnavailable
}
func (Unavailable) SetWorkloadAlias(context.Context, WorkloadIdentity, string, string) error {
	return ErrUnavailable
}
