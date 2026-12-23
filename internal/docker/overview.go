package docker

import (
	"context"
	"database/sql"
	"encoding/json"
	"github.com/shirou/gopsutil/v4/load"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/host"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/net"
)

type Capacity struct {
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}
type Traffic struct {
	Received uint64 `json:"received"`
	Sent     uint64 `json:"sent"`
}
type HostMetrics struct {
	Source        string              `json:"source"`
	Sample        time.Time           `json:"sample"`
	Errors        map[string]string   `json:"errors"`
	Swap          *Capacity           `json:"swap"`
	Load          *float64            `json:"load"`
	Filesystems   map[string]Capacity `json:"filesystems"`
	CPUPercent    *float64            `json:"cpuPercent"`
	RAM           *Capacity           `json:"ram"`
	Disk          *Capacity           `json:"disk"`
	Network       *Traffic            `json:"network"`
	UptimeSeconds *uint64             `json:"uptimeSeconds"`
}

type HostReader struct {
	diskPath string
	mu       sync.Mutex
	previous *cpu.TimesStat
}

func NewHostReader(dataDir string) *HostReader { return &HostReader{diskPath: dataDir} }

func (reader *HostReader) Read(ctx context.Context) HostMetrics {
	result := HostMetrics{Source: "Native host", Sample: time.Now().UTC(), Errors: map[string]string{}, Filesystems: map[string]Capacity{}}
	if swap, err := mem.SwapMemoryWithContext(ctx); err == nil {
		result.Swap = &Capacity{Used: swap.Used, Total: swap.Total}
	}
	if avg, err := load.AvgWithContext(ctx); err == nil {
		result.Load = &avg.Load1
	}
	reader.mu.Lock()
	if times, err := cpu.TimesWithContext(ctx, false); err == nil && len(times) == 1 {
		current := times[0]
		if previous := reader.previous; previous != nil {
			total := current.Total() - previous.Total()
			idle := current.Idle + current.Iowait - previous.Idle - previous.Iowait
			if total > 0 && idle >= 0 && idle <= total {
				percentage := 100 * (total - idle) / total
				result.CPUPercent = &percentage
			}
		}
		reader.previous = &current
	}
	reader.mu.Unlock()
	if resultRAM, err := mem.VirtualMemoryWithContext(ctx); err == nil && resultRAM.Total > 0 {
		result.RAM = &Capacity{Used: resultRAM.Used, Total: resultRAM.Total}
	}
	if volume, err := disk.UsageWithContext(ctx, reader.diskPath); err == nil && volume.Total > 0 {
		result.Disk = &Capacity{Used: volume.Used, Total: volume.Total}
	}
	if traffic, err := net.IOCountersWithContext(ctx, false); err == nil && len(traffic) == 1 {
		result.Network = &Traffic{Received: traffic[0].BytesRecv, Sent: traffic[0].BytesSent}
	}
	if uptime, err := host.UptimeWithContext(ctx); err == nil {
		result.UptimeSeconds = &uptime
	}
	if result.Disk != nil {
		result.Filesystems[reader.diskPath] = *result.Disk
	}
	for k, missing := range map[string]bool{"cpu": result.CPUPercent == nil, "ram": result.RAM == nil, "disk": result.Disk == nil, "swap": result.Swap == nil, "load": result.Load == nil, "network": result.Network == nil, "uptime": result.UptimeSeconds == nil} {
		if missing {
			result.Errors[k] = "unavailable"
		}
	}
	if result.CPUPercent == nil {
		result.Errors["cpu"] = "warming_up_or_reset"
	}
	return result
}

func Snapshot(ctx context.Context) HostMetrics {
	return snapshotAt("/run/infralite-host/metrics.json", time.Now())
}
func snapshotAt(path string, now time.Time) HostMetrics {
	m := HostMetrics{}
	reason := "missing_or_invalid"
	if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Size() < 65536 {
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &m) == nil {
			if age := now.Sub(m.Sample); age >= 0 && age <= 30*time.Second {
				m.Source = "Linux collector"
				return m
			}
			reason = "stale"
		}
	}
	return HostMetrics{Source: "Linux collector", Sample: m.Sample, Errors: map[string]string{"collector": reason}}
}

type HealthCounts struct {
	Running   int `json:"running"`
	Stopped   int `json:"stopped"`
	Healthy   int `json:"healthy"`
	Unhealthy int `json:"unhealthy"`
	Starting  int `json:"starting"`
	Unchecked int `json:"unchecked"`
}

type EngineConnection struct {
	Version      string `json:"version"`
	OS           string `json:"os"`
	Architecture string `json:"architecture"`
}

type Overview struct {
	Engine               *EngineConnection      `json:"engine,omitempty"`
	LastConnection       *time.Time             `json:"lastConnection,omitempty"`
	History              []HostMetrics          `json:"history"`
	Consumers            []Consumer             `json:"consumers"`
	Mode                 string                 `json:"mode"`
	Daemon               string                 `json:"daemon"`
	ManagerUptimeSeconds int64                  `json:"managerUptimeSeconds"`
	Host                 HostMetrics            `json:"host"`
	Containers           *HealthCounts          `json:"containers"`
	Activity             []platform.AuditRecord `json:"activity"`
}

func (s *Service) RegisterOverview(r chi.Router, db *sql.DB, readHost func(context.Context) HostMetrics, started time.Time) {
	r.Get("/overview", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		result := Overview{Mode: s.mode, Daemon: "unavailable", ManagerUptimeSeconds: int64(time.Since(started) / time.Second)}
		s.samples.Lock()
		result.History = append([]HostMetrics{}, s.samples.history...)
		result.Consumers = append([]Consumer{}, s.samples.consumers...)
		s.samples.Unlock()
		if len(result.History) > 0 {
			result.Host = result.History[len(result.History)-1]
		} else if readHost != nil {
			result.Host = readHost(ctx)
		}
		if items, err := s.inventory.Containers(ctx); err == nil {
			result.Daemon = "available"
			if engine, ok := s.inventory.(interface {
				Connection(context.Context) (EngineConnection, error)
			}); ok {
				if info, err := engine.Connection(ctx); err == nil {
					result.Engine = &info
				}
				s.samples.Lock()
				s.lastConnection = time.Now().UTC()
				s.samples.Unlock()
			}
			result.Containers = &HealthCounts{}
			for _, item := range items {
				if item.State == "running" || item.State == "paused" || item.State == "restarting" {
					result.Containers.Running++
				} else {
					result.Containers.Stopped++
				}
				switch item.Health {
				case "healthy":
					result.Containers.Healthy++
				case "unhealthy":
					result.Containers.Unhealthy++
				case "starting":
					result.Containers.Starting++
				default:
					result.Containers.Unchecked++
				}
			}
		}
		s.samples.Lock()
		last := s.lastConnection
		s.samples.Unlock()
		if !last.IsZero() {
			result.LastConnection = &last
		}
		if s.mode == "demo" {
			result.Daemon = "simulated"
		}
		activityCtx, release := context.WithTimeout(r.Context(), 2*time.Second)
		defer release()
		items, err := platform.RecentAudit(activityCtx, db, 0, 10)
		if err != nil {
			platform.Problem(w, r, 503, "state_unavailable", "Recent activity is unavailable.")
			return
		}
		result.Activity = items
		platform.JSON(w, 200, result)
	})
	r.Get("/audit", auditList(db))
	r.Get("/events", auditList(db))
}

func auditList(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if raw := r.URL.Query().Get("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > 200 {
				platform.Problem(w, r, 422, "invalid_limit", "Use a limit between 1 and 200.")
				return
			}
			limit = parsed
		}
		var before int64
		if cursor := r.URL.Query().Get("cursor"); cursor != "" {
			parsed, err := strconv.ParseInt(cursor, 10, 64)
			if err != nil || parsed <= 0 {
				platform.Problem(w, r, 422, "invalid_cursor", "Invalid activity cursor.")
				return
			}
			before = parsed
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		action, outcome := r.URL.Query().Get("action"), r.URL.Query().Get("outcome")
		if len(action) > 128 || len(outcome) > 64 {
			platform.Problem(w, r, 422, "invalid_filter", "Audit filter is too long.")
			return
		}
		items, err := platform.SearchAudit(ctx, db, before, limit+1, action, outcome)
		if err != nil {
			platform.Problem(w, r, 503, "state_unavailable", "Recent activity is unavailable.")
			return
		}
		next := ""
		if len(items) > limit {
			items = items[:limit]
			next = items[limit-1].ID
		}
		platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
	}
}
