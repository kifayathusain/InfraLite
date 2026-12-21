package docker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

func (e *Engine) Change(ctx context.Context, id string, a Change) error {
	var err error
	timeout := 10
	switch a.Action {
	case "start":
		_, err = e.client.ContainerStart(ctx, id, client.ContainerStartOptions{})
	case "stop":
		_, err = e.client.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &timeout})
	case "restart":
		_, err = e.client.ContainerRestart(ctx, id, client.ContainerRestartOptions{Timeout: &timeout})
	case "pause":
		_, err = e.client.ContainerPause(ctx, id, client.ContainerPauseOptions{})
	case "resume":
		_, err = e.client.ContainerUnpause(ctx, id, client.ContainerUnpauseOptions{})
	case "remove":
		_, err = e.client.ContainerRemove(ctx, id, client.ContainerRemoveOptions{})
	case "connect":
		_, err = e.client.NetworkConnect(ctx, a.NetworkID, client.NetworkConnectOptions{Container: id})
	case "disconnect":
		_, err = e.client.NetworkDisconnect(ctx, a.NetworkID, client.NetworkDisconnectOptions{Container: id})
	case "update":
		options := client.ContainerUpdateOptions{}
		if a.RestartPolicy != nil {
			options.RestartPolicy = &container.RestartPolicy{Name: container.RestartPolicyMode(*a.RestartPolicy), MaximumRetryCount: a.RestartRetries}
		}
		if a.MemoryBytes != nil || a.NanoCPUs != nil {
			options.Resources = &container.Resources{}
			if a.MemoryBytes != nil {
				current, inspectErr := e.Container(ctx, id)
				if inspectErr != nil {
					return inspectErr
				}
				if current.ID != id || current.Ownership == "self" {
					return ErrConflict
				}
				options.Resources.Memory = *a.MemoryBytes
				options.Resources.MemorySwap = memorySwapLimit(*a.MemoryBytes, current.MemoryBytes, current.memorySwap)
			}
			if a.NanoCPUs != nil {
				options.Resources.NanoCPUs = *a.NanoCPUs
			}
		}
		_, err = e.client.ContainerUpdate(ctx, id, options)
	default:
		return ErrConflict
	}
	if errdefs.IsInvalidArgument(err) || errdefs.IsNotModified(err) || errdefs.IsPermissionDenied(err) {
		return ErrConflict
	}
	return engineErr(err)
}

func (e *Engine) Stats(ctx context.Context, id string) (Stats, error) {
	response, err := e.client.ContainerStats(ctx, id, client.ContainerStatsOptions{IncludePreviousSample: true})
	if err != nil {
		return Stats{}, engineErr(err)
	}
	defer response.Body.Close()
	var raw container.StatsResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&raw); err != nil {
		return Stats{}, ErrUnavailable
	}
	out := Stats{MemoryBytes: raw.MemoryStats.Usage, MemoryLimit: raw.MemoryStats.Limit, SampledAt: raw.Read.UTC()}
	current, prior := raw.CPUStats, raw.PreCPUStats
	if current.CPUUsage.TotalUsage >= prior.CPUUsage.TotalUsage && current.SystemUsage > prior.SystemUsage && prior.SystemUsage > 0 {
		count := current.OnlineCPUs
		if count == 0 {
			count = uint32(len(current.CPUUsage.PercpuUsage))
		}
		if count > 0 {
			percent := float64(current.CPUUsage.TotalUsage-prior.CPUUsage.TotalUsage) * 100 * float64(count) / float64(current.SystemUsage-prior.SystemUsage)
			out.CPUPercent = &percent
		}
	}
	for _, network := range raw.Networks {
		out.Network.Received += network.RxBytes
		out.Network.Sent += network.TxBytes
	}
	return out, nil
}
func (e *Engine) Logs(ctx context.Context, id string, options LogOptions) (LogSource, error) {
	view, err := e.client.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return LogSource{}, engineErr(err)
	}
	if view.Container.ID != id || view.Container.Config == nil {
		return LogSource{}, ErrConflict
	}
	response, err := e.client.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		Tail: strconv.Itoa(options.Tail), Since: options.Since, ShowStdout: options.Stream != "stderr", ShowStderr: options.Stream != "stdout", Follow: options.Follow, Timestamps: true,
	})
	if err != nil {
		if errdefs.IsInvalidArgument(err) {
			return LogSource{}, errors.Join(ErrConflict, err)
		}
		return LogSource{}, engineErr(err)
	}
	return LogSource{Body: response, Multiplexed: !view.Container.Config.Tty}, nil
}

func (Unavailable) Change(context.Context, string, Change) error { return ErrUnavailable }
func (Unavailable) Stats(context.Context, string) (Stats, error) { return Stats{}, ErrUnavailable }
func (Unavailable) Logs(context.Context, string, LogOptions) (LogSource, error) {
	return LogSource{}, ErrUnavailable
}

func (d *Demo) Change(_ context.Context, id string, a Change) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	c, ok := d.containers[id]
	if !ok {
		return ErrMissing
	}
	switch a.Action {
	case "start", "restart", "resume":
		c.State = "running"
	case "stop":
		c.State = "exited"
	case "pause":
		c.State = "paused"
	case "remove":
		delete(d.containers, id)
		return nil
	case "connect":
		c.NetworkIDs = append(append([]string(nil), c.NetworkIDs...), a.NetworkID)
		sort.Strings(c.NetworkIDs)
	case "disconnect":
		c.NetworkIDs = slices.DeleteFunc(append([]string(nil), c.NetworkIDs...), func(id string) bool { return id == a.NetworkID })
	case "update":
		if a.RestartPolicy != nil {
			c.RestartPolicy = *a.RestartPolicy
			c.RestartRetries = a.RestartRetries
		}
		if a.MemoryBytes != nil {
			c.memorySwap = memorySwapLimit(*a.MemoryBytes, c.MemoryBytes, c.memorySwap)
			c.MemoryBytes = *a.MemoryBytes
		}
		if a.NanoCPUs != nil {
			c.NanoCPUs = *a.NanoCPUs
		}
	default:
		return ErrConflict
	}
	d.containers[id] = c
	return nil
}
func (d *Demo) Stats(ctx context.Context, id string) (Stats, error) {
	if _, err := d.Container(ctx, id); err != nil {
		return Stats{}, err
	}
	percent := 1.5
	return Stats{CPUPercent: &percent, MemoryBytes: 16 << 20, MemoryLimit: 128 << 20, Network: Traffic{Received: 1024, Sent: 2048}, SampledAt: time.Now().UTC()}, nil
}

// Docker's swap limit includes RAM. Preserve the existing swap allowance,
// using Docker's default allowance when the container had no explicit limit.
func memorySwapLimit(memory, beforeMemory, beforeSwap int64) int64 {
	if beforeSwap < 0 {
		return beforeSwap
	}
	allowance := memory
	if beforeSwap > 0 {
		allowance = max(0, beforeSwap-beforeMemory)
	}
	return memory + min(allowance, math.MaxInt64-memory)
}
