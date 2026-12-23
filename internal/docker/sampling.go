package docker

import (
	"context"
	"fmt"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"log/slog"
	"sync"
	"time"
)

type Consumer struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Health string `json:"health"`
	Stats  *Stats `json:"stats"`
}
type sampler struct {
	sync.Mutex
	history   []HostMetrics
	consumers []Consumer
}

func (s *sampler) add(m HostMetrics) {
	s.Lock()
	defer s.Unlock()
	s.history = append(s.history, m)
	if len(s.history) > 60 {
		s.history = s.history[1:]
	}
}
func (s *Service) Sample(ctx context.Context, host func(context.Context) HostMetrics) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	cache := map[string]*Stats{}
	offset := 0
	for ctx.Err() == nil {
		cycle, cancel := context.WithTimeout(ctx, 8*time.Second)
		if host != nil {
			m := host(cycle)
			s.samples.add(m)
			s.observeHost(cycle, m)
		}
		items, err := s.inventory.Containers(cycle)
		if err == nil {
			for _, c := range items {
				if c.Health == "healthy" || c.Health == "unhealthy" {
					s.issue(cycle, "Container health", c.ID, c.Name+" failed its health check", c.Health == "unhealthy")
				}
			}
			next := map[string]*Stats{}
			rows := []Consumer{}
			for i := range items {
				c := items[(i+offset)%len(items)]
				if c.State != "running" {
					continue
				}
				stat := cache[c.ID]
				if stat != nil && time.Since(stat.SampledAt) > 60*time.Second {
					stat = nil
				}
				if len(rows) < 6 && s.lifecycle != nil && cycle.Err() == nil {
					if v, e := s.lifecycle.Stats(cycle, c.ID); e == nil {
						stat = &v
					}
				}
				next[c.ID] = stat
				rows = append(rows, Consumer{c.ID, c.Name, c.Health, stat})
			}
			cache = next
			if len(items) > 0 {
				offset = (offset + 6) % len(items)
			}
			s.samples.Lock()
			s.samples.consumers = rows
			s.samples.Unlock()
		} else {
			s.samples.Lock()
			s.samples.consumers = nil
			s.samples.Unlock()
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) issue(ctx context.Context, kind, target, detail string, active bool) {
	if s.db != nil {
		if err := platform.ObserveIssue(ctx, s.db, time.Now(), kind, target, detail, active); err != nil && ctx.Err() == nil {
			slog.Warn("issue observation unavailable")
		}
	}
}

func sustained(history []HostMetrics, value func(HostMetrics) float64) (bool, bool) {
	if len(history) == 0 {
		return false, false
	}
	last := history[len(history)-1]
	if value(last) < 0 {
		return false, false
	}
	if value(last) < 90 {
		return false, true
	}
	if len(history) < 3 {
		return false, false
	}
	for i := len(history) - 3; i < len(history)-1; i++ {
		gap := history[i+1].Sample.Sub(history[i].Sample)
		if gap <= 0 || gap > 20*time.Second || value(history[i]) < 90 {
			return false, false
		}
	}
	return true, true
}
func (s *Service) observeHost(ctx context.Context, m HostMetrics) {
	if m.Source == "Linux collector" {
		s.issue(ctx, "Collector", "Host", m.Errors["collector"], m.Errors["collector"] != "")
	}
	s.samples.Lock()
	history := append([]HostMetrics{}, s.samples.history...)
	s.samples.Unlock()
	for kind, value := range map[string]func(HostMetrics) float64{
		"CPU": func(h HostMetrics) float64 {
			if h.CPUPercent == nil {
				return -1
			}
			return *h.CPUPercent
		},
		"RAM": func(h HostMetrics) float64 {
			if h.RAM == nil || h.RAM.Total == 0 {
				return -1
			}
			return 100 * float64(h.RAM.Used) / float64(h.RAM.Total)
		},
	} {
		if active, known := sustained(history, value); known {
			s.issue(ctx, kind, "Host", fmt.Sprintf("%.1f%% over three samples (90%% threshold)", value(m)), active)
		}
	}
	for path, c := range m.Filesystems {
		if c.Total > 0 {
			p := 100 * float64(c.Used) / float64(c.Total)
			s.issue(ctx, "Disk", path, fmt.Sprintf("%.1f%% used", p), p >= 90)
		}
	}
}
