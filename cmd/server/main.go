package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/applications"
	"github.com/kifayathusain/InfraLite/internal/backups"
	"github.com/kifayathusain/InfraLite/internal/compose"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/postgres"
	"github.com/kifayathusain/InfraLite/internal/proxy"
	"github.com/kifayathusain/InfraLite/internal/registry"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "probe" {
		if len(os.Args) != 5 {
			os.Exit(2)
		}
		port, err := strconv.Atoi(os.Args[3])
		if err != nil || docker.ProbeHTTP(context.Background(), os.Args[2], port, os.Args[4]) != nil {
			os.Exit(1)
		}
		return
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, logger); err != nil {
		logger.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	cfg, err := platform.ConfigFrom(os.Getenv)
	if err != nil {
		return err
	}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	db, err := platform.OpenState(startup, cfg)
	defer cancel()
	if err != nil {
		return err
	}
	defer db.Close()
	auth, err := platform.NewAuth(startup, db, cfg, time.Now, logger)
	if err != nil {
		return err
	}
	cancel()
	var caddyRuntime proxy.Runtime
	var postgresEngine *docker.Engine
	var backend interface {
		docker.Inventory
		docker.Lifecycle
		docker.Housekeeping
		registry.ImageEngine
		applications.Engine
	} = docker.NewDemo()
	if cfg.Mode == "local" {
		socket := cfg.DockerSocket
		hostname, _ := os.Hostname()
		engine, engineErr := docker.NewEngine(socket, hostname)
		if engineErr != nil {
			logger.Warn("Docker disabled", "error", engineErr)
			backend = docker.Unavailable{}
		} else {
			engine.SetProbeImage(os.Getenv("INFRALITE_PROBE_IMAGE"))
			backend = engine
			postgresEngine = engine
			caddyRuntime = engine.Caddy(os.Getenv("INFRALITE_CADDY_CONTAINER"))
			defer engine.Close()
		}
	}
	secrets := platform.NewSecrets(os.Getenv("INFRALITE_MASTER_KEY_FILE"))
	auth.SecuritySecrets(secrets)
	distribution := registry.NewDistribution(nil)
	var prober registry.Prober = distribution
	if cfg.Mode == "demo" {
		prober = registry.DemoProbe{}
	}
	registries, err := registry.New(db, secrets, strings.Split(os.Getenv("INFRALITE_REGISTRY_HOSTS"), ","), prober)
	if err != nil {
		return errors.New("INFRALITE_REGISTRY_HOSTS must contain comma-separated host names")
	}
	service := docker.NewService(backend, cfg.Mode)
	service.EnableHousekeeping(backend)
	jobs := service.EnableLifecycle(db, backend, auth, func(err error) { logger.Error("job state", "error", err) })
	if endpoint := os.Getenv("INFRALITE_NOTIFICATION_WEBHOOK"); endpoint != "" {
		if webhook, err := platform.NewWebhook(endpoint); err == nil {
			jobs.ConfigureNotifications(webhook)
		} else {
			logger.Warn("Invalid notification webhook; disabled")
		}
	}
	pg := postgres.New(db, secrets, nil, jobs)
	if postgresEngine != nil {
		pg = postgres.New(db, secrets, postgresEngine, jobs)
	}
	if err := pg.ConnectionSettings(auth, os.Getenv("INFRALITE_PGADMIN_URL")); err != nil {
		logger.Warn("Invalid pgAdmin shortcut configuration")
	}
	var remote registry.Remote = distribution
	if cfg.Mode == "demo" {
		remote = registry.DemoProbe{}
	}
	images := registry.NewImages(registries, backend, remote, db, jobs)
	apps := applications.New(db, backend, images, jobs)
	var roots []string
	if runtime.GOOS == "linux" && cfg.Mode == "local" && !cfg.ContainerLoopback {
		if _, err := os.Stat("/.dockerenv"); os.IsNotExist(err) {
			roots = filepath.SplitList(os.Getenv("INFRALITE_BIND_ROOTS"))
		}
	}
	if err := apps.ConfigureStorage(secrets, roots); err != nil {
		logger.Warn("Approved application bind roots are invalid")
	}
	var composeRunner compose.Runner
	if cfg.Mode == "local" {
		composeRunner = compose.NewCLI(cfg.DockerSocket)
	}
	projects := compose.New(db, jobs, backend, composeRunner, os.Getenv("INFRALITE_COMPOSE_ROOT"))
	service.OwnedControls(apps.ControlContainer, projects.ControlContainer)
	var demoCaddy *proxy.DemoRuntime
	if cfg.Mode == "demo" && os.Getenv("INFRALITE_CADDY_DIR") != "" {
		demoCaddy = proxy.NewDemoRuntime(os.Getenv("INFRALITE_CADDY_DIR"), backend)
		caddyRuntime = demoCaddy
	}
	proxyService := proxy.New(caddyRuntime, os.Getenv("INFRALITE_CADDY_DIR"), os.Getenv("INFRALITE_CADDY_HOST_DIR"))
	origin, _ := url.Parse(cfg.Origin)
	proxyService.Editor(append(strings.Split(os.Getenv("INFRALITE_CADDY_PROTECTED_HOSTS"), ","), origin.Hostname()), strings.Split(os.Getenv("INFRALITE_CADDY_UPSTREAMS"), ","))
	var proxyProbe proxy.Prober
	if probe, err := proxy.NewHTTPProbe(os.Getenv("INFRALITE_CADDY_PROBE_ORIGIN"), os.Getenv("INFRALITE_CADDY_HTTPS_PROBE_ORIGIN"), os.Getenv("INFRALITE_CADDY_CA_FILE")); err == nil {
		proxyProbe = probe
	}
	if demoCaddy != nil {
		proxyProbe = demoCaddy
	}
	proxyService.Mutations(db, jobs, cfg.DataDir, proxyProbe)
	apps.Proxy(proxyService)
	service.ContainerRoutes(proxyService.ContainerRoutes, proxyService.RemoveManagedContainerRoutes)
	projects.ContainerRoutes(proxyService.ContainerRoutes)
	backupDir := os.Getenv("INFRALITE_BACKUP_DIR")
	if backupDir == "" {
		backupDir = filepath.Join(cfg.DataDir, "backups")
	}
	var backupTools backups.Tools
	if cfg.Mode == "local" {
		backupTools = backups.CLI{}
	}
	recoveryService := backups.New(db, jobs, pg, backupTools, backupDir)
	if imageID := os.Getenv("INFRALITE_CLEANUP_IMAGE_ID"); imageID != "" {
		if err := service.ScheduleImageCleanup(imageID); err != nil {
			return err
		}
		recoveryService.ScheduleImageCleanup(imageID)
	}
	recoveryService.Secrets(secrets)
	gcs := backups.NewGCS(os.Getenv("INFRALITE_GCS_TOKEN_FILE"))
	if gcs == nil && os.Getenv("INFRALITE_GCS_ADC") == "1" {
		gcs, err = backups.NewGCSWithADC(ctx)
		if err != nil {
			logger.Warn("Google Cloud Storage unavailable", "error", err)
		}
	}
	recoveryService.Cloud(gcs)
	recoveryService.SetRoot(os.Getenv("INFRALITE_BACKUP_FILE_ROOT"))
	dockerExecute := jobs.Execute
	jobs.Execute = func(ctx context.Context, job platform.Job) platform.JobResult {
		if strings.HasPrefix(job.Operation, "backup.") {
			return recoveryService.Execute(ctx, job)
		}
		if strings.HasPrefix(job.Operation, "postgres.") {
			return pg.Execute(ctx, job)
		}
		if strings.HasPrefix(job.Operation, "proxy.") {
			return proxyService.Execute(ctx, job)
		}
		if job.Operation == "compose.action" || job.Operation == "compose.remove" {
			return projects.Execute(ctx, job)
		}
		if strings.HasPrefix(job.Operation, "app.") {
			return apps.Execute(ctx, job)
		}
		if job.Operation == "image.resolve-pull" {
			return images.Execute(ctx, job)
		}
		return dockerExecute(ctx, job)
	}
	dockerObserve := jobs.Observe
	jobs.Observe = func(ctx context.Context, job platform.Job) string {
		if strings.HasPrefix(job.Operation, "backup.") {
			return "Check backup history and any retained staging files."
		}
		if strings.HasPrefix(job.Operation, "postgres.") {
			return pg.Observe(ctx, job)
		}
		if strings.HasPrefix(job.Operation, "app.") {
			return apps.Observe(ctx, job)
		}
		if strings.HasPrefix(job.Operation, "proxy.") {
			return proxyService.Observe(ctx, job.ID)
		}
		if job.Operation == "compose.action" || job.Operation == "compose.remove" {
			return projects.Observe(ctx, job)
		}
		if dockerObserve != nil {
			return dockerObserve(ctx, job)
		}
		return ""
	}
	recovery, release := context.WithTimeout(ctx, 10*time.Second)
	if err := proxyService.Recover(recovery); err != nil {
		logger.Warn("Caddy recovery could not complete")
	}
	err = jobs.Recover(recovery)
	release()
	if err != nil {
		return err
	}
	workerCtx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	noticeDone := make(chan struct{})
	go func() { defer close(noticeDone); jobs.RunNotifications(workerCtx) }()
	defer func() { stopWorker(); <-noticeDone }()
	go func() { defer close(workerDone); jobs.Run(workerCtx) }()
	defer func() { stopWorker(); <-workerDone }()
	scheduleDone := make(chan struct{})
	go func() {
		defer close(scheduleDone)
		recoveryService.RunSchedules(workerCtx, func(err error) { logger.Warn("backup scheduler failed") })
	}()
	defer func() { stopWorker(); <-scheduleDone }()
	var hostReader func(context.Context) docker.HostMetrics
	if cfg.Mode == "local" && os.Getenv("INFRALITE_HOST_METRICS") == "snapshot" {
		hostReader = docker.Snapshot
	} else if cfg.Mode == "local" && !cfg.ContainerLoopback {
		if _, err := os.Stat("/.dockerenv"); os.IsNotExist(err) {
			if _, err := os.Stat("/run/.containerenv"); os.IsNotExist(err) {
				hostReader = docker.NewHostReader(cfg.DataDir).Read
			}
		}
	}
	if cfg.Mode == "local" && os.Getenv("INFRALITE_CADDY_CONTAINER") != "" {
		monitorDone := make(chan struct{})
		go func() { defer close(monitorDone); proxyService.Monitor(workerCtx) }()
		defer func() { stopWorker(); <-monitorDone }()
	}
	sampleDone := make(chan struct{})
	go func() { defer close(sampleDone); service.Sample(workerCtx, hostReader) }()
	defer func() { stopWorker(); <-sampleDone }()
	server := &http.Server{
		Addr: cfg.Addr, BaseContext: func(net.Listener) context.Context { return ctx }, Handler: handler(db, auth, service, registries, images, apps, projects, proxyService, pg, recoveryService, hostReader, logger), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	logger.Info("InfraLite listening", "address", cfg.Addr, "mode", cfg.Mode)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func handler(db *sql.DB, auth *platform.Auth, service *docker.Service, registries *registry.Service, images *registry.Images, apps *applications.Service, projects *compose.Service, proxyService *proxy.Service, pg *postgres.Service, recoveryService *backups.Service, hostReader func(context.Context) docker.HostMetrics, logger *slog.Logger) http.Handler {
	started := time.Now()
	return platform.Router(func(api chi.Router) {
		auth.Register(api)
		api.Group(func(operational chi.Router) {
			operational.Use(auth.Require)
			platform.RegisterIssues(operational, db)
			service.Register(operational)
			service.RegisterApplicationActions(operational)
			registries.Register(operational)
			images.Register(operational)
			apps.Register(operational)
			projects.Register(operational)
			proxyService.Register(operational)
			pg.Register(operational)
			recoveryService.Register(operational)
			service.RegisterOverview(operational, db, hostReader, started)
		})
		api.Get("/ready", func(w http.ResponseWriter, r *http.Request) {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			if db.PingContext(ctx) != nil {
				platform.Problem(w, r, 503, "state_unavailable", "SQLite is unavailable.")
				return
			}
			platform.JSON(w, 200, map[string]string{"status": "ready"})
		})
	}, platform.Requests(logger), auth.Host)
}
