package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// Measures the in-process disposable demo console (including Go test harness).
// No Docker mutations, cloud calls, or production state.
func TestLocalResourceMeasurements(t *testing.T) {
	if os.Getenv("INFRALITE_TEST_BENCH") != "1" {
		t.Skip("opt-in resource measurement")
	}
	duration := 5 * time.Minute
	if raw := os.Getenv("INFRALITE_TEST_BENCH_SECONDS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 5 || n > 600 {
			t.Fatal("duration must be 5-600 seconds")
		}
		duration = time.Duration(n) * time.Second
	}
	origin, bootstrap := startTestConsole(t)
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
	secret, err := os.ReadFile(bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	post := func(path string, body map[string]string) int {
		raw, _ := json.Marshal(body)
		r, _ := http.NewRequest("POST", origin+"/api/v1"+path, bytes.NewReader(raw))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	password := "benchmark-fixture-password"
	if code := post("/setup", map[string]string{"username": "benchmark", "password": password, "bootstrapToken": strings.TrimSpace(string(secret))}); code != 201 {
		t.Fatal("setup failed", code)
	}
	if code := post("/session", map[string]string{"username": "benchmark", "password": password}); code != 200 {
		t.Fatal("login failed", code)
	}
	p, err := process.NewProcess(int32(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("OS=%s architecture=%s Go=%s mode=demo fixtures=3 interval=5s duration=%s process=manager+test-harness", runtime.GOOS, runtime.GOARCH, runtime.Version(), duration)
	type sample struct {
		Scenario   string  `json:"scenario"`
		RSSMiB     float64 `json:"rssMiB"`
		CPUPercent float64 `json:"cpuPercent"`
	}
	measure := func(name string, poll, logs bool) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			defer close(done)
			if !poll && !logs {
				<-ctx.Done()
				return
			}
			if logs {
				path := origin + "/api/v1/containers/" + strings.Repeat("2", 64) + "/logs?tail=10&follow=1"
				for ctx.Err() == nil {
					req, _ := http.NewRequestWithContext(ctx, "GET", path, nil)
					resp, err := (&http.Client{Jar: jar}).Do(req)
					if err != nil {
						return
					}
					if resp.StatusCode != 200 {
						resp.Body.Close()
						t.Errorf("log fixture returned %d", resp.StatusCode)
						return
					}
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Second):
					}
				}
				return
			}
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				req, _ := http.NewRequestWithContext(ctx, "GET", origin+"/api/v1/overview", nil)
				resp, err := client.Do(req)
				if err == nil {
					if resp.StatusCode != 200 {
						t.Errorf("poll returned %d", resp.StatusCode)
					}
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				} else if ctx.Err() == nil {
					t.Error("poll failed")
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		defer func() { cancel(); <-done }()
		start := time.Now()
		sampleAt := start
		previous, err := p.Times()
		if err != nil {
			t.Fatal(err)
		}
		peakRSS, peakCPU := 0.0, 0.0
		for time.Since(start) < duration {
			time.Sleep(5 * time.Second)
			at := time.Now()
			mem, err := p.MemoryInfo()
			if err != nil {
				t.Fatal(err)
			}
			times, err := p.Times()
			if err != nil {
				t.Fatal(err)
			}
			elapsed := at.Sub(sampleAt).Seconds()
			sampleAt = at
			cpu := 100 * (times.User + times.System - previous.User - previous.System) / elapsed
			rss := float64(mem.RSS) / (1024 * 1024)
			peakRSS = max(peakRSS, rss)
			peakCPU = max(peakCPU, cpu)
			previous = times
			line, _ := json.Marshal(sample{Scenario: name, RSSMiB: rss, CPUPercent: cpu})
			fmt.Println(string(line))
		}
		t.Logf("%s peak RSS=%.2f MiB peak CPU=%.2f%% (one core)", name, peakRSS, peakCPU)
	}
	time.Sleep(5 * time.Second)
	measure("idle", false, false)
	measure("overview-polling", true, false)
	measure("demo-log-stream", false, true)
	t.Log("PostgreSQL backup and image layers require a separate real recovery image/fixture; not measured by demo benchmark.")
}
