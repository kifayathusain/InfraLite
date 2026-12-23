package main

import (
	"context"
	"encoding/json"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/shirou/gopsutil/v4/disk"
	"log"
	"os"
	"path/filepath"
	"time"
)

func main() {
	dir := "/run/infralite-host"
	if err := os.MkdirAll(dir, 0755); err != nil {
		log.Fatal(err)
	}
	reader := docker.NewHostReader("/")
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		m := reader.Read(ctx)
		for _, path := range os.Args[1:] {
			if !filepath.IsAbs(path) {
				log.Fatal("use absolute mount paths")
			}
			if d, e := disk.UsageWithContext(ctx, path); e == nil {
				m.Filesystems[path] = docker.Capacity{Used: d.Used, Total: d.Total}
			} else {
				m.Errors[path] = "unavailable"
			}
		}
		cancel()
		b, e := json.Marshal(m)
		if e == nil {
			e = os.WriteFile(dir+"/metrics.tmp", b, 0644)
		}
		if e == nil {
			e = os.Rename(dir+"/metrics.tmp", dir+"/metrics.json")
		}
		if e != nil {
			log.Print(e)
		}
		time.Sleep(5 * time.Second)
	}
}
