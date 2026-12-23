package applications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/registry"
)

type Engine interface {
	SetWorkloadRestart(context.Context, docker.WorkloadIdentity, string) error
	SetWorkloadAlias(context.Context, docker.WorkloadIdentity, string, string) error
	Volume(context.Context, string) (docker.Item, error)
	Containers(context.Context) ([]docker.Container, error)
	Network(context.Context, string) (docker.Item, error)
	CreateWorkload(context.Context, docker.Workload) (string, error)
	Workload(context.Context, docker.WorkloadIdentity) (docker.WorkloadView, error)
	ChangeWorkload(context.Context, docker.WorkloadIdentity, string) error
	ProbeWorkload(context.Context, docker.WorkloadIdentity, string, int, string) error
}
type Config struct {
	Domains      *Domains   `json:"domains,omitempty"`
	Variables    []Variable `json:"env,omitempty"`
	Mounts       []Storage  `json:"mounts,omitempty"`
	ImageDigest  string     `json:"imageDigest,omitempty"`
	Image        string     `json:"image"`
	RegistryID   string     `json:"registryId,omitempty"`
	PullPolicy   string     `json:"pullPolicy"`
	NetworkID    string     `json:"networkId"`
	Port         int        `json:"internalPort"`
	HostPort     int        `json:"loopbackPort,omitempty"`
	Restart      string     `json:"restartPolicy"`
	Memory       int64      `json:"memoryBytes,omitempty"`
	CPUs         int64      `json:"nanoCpus,omitempty"`
	Health       Health     `json:"health"`
	DockerHealth *Health    `json:"dockerHealth,omitempty"`
}
type Health struct {
	Path    string `json:"path"`
	Timeout int    `json:"timeoutSeconds"`
}

func (c Config) imageRequest() registry.ImageRequest {
	return registry.ImageRequest{Reference: c.Image, RegistryID: c.RegistryID, Policy: c.PullPolicy, ExpectedDigest: c.ImageDigest}
}

type App struct {
	Runtime           string    `json:"runtime,omitempty"`
	ContainerID       string    `json:"containerId,omitempty"`
	DNSStatus         string    `json:"dnsStatus,omitempty"`
	CertificateStatus string    `json:"certificateStatus,omitempty"`
	Endpoint          string    `json:"endpoint,omitempty"`
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Revision          int       `json:"revision"`
	Config            Config    `json:"config"`
	Active            string    `json:"activeDeployment,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
}
type Deployment struct {
	ProxyRevision     string    `json:"proxyRevision,omitempty"`
	DNSStatus         string    `json:"dnsStatus,omitempty"`
	CertificateStatus string    `json:"certificateStatus,omitempty"`
	ID                string    `json:"id"`
	AppID             string    `json:"appId"`
	JobID             string    `json:"jobId"`
	Revision          int       `json:"revision"`
	ImageID           string    `json:"imageId"`
	Digest            string    `json:"digest"`
	ContainerID       string    `json:"containerId,omitempty"`
	State             string    `json:"state"`
	CreatedAt         time.Time `json:"createdAt"`
	Config            Config    `json:"config"`
}
type Service struct {
	proxy   ProxySwitcher
	secrets platform.Secrets
	roots   []string
	db      *sql.DB
	engine  Engine
	images  *registry.Images
	jobs    *platform.Jobs
}

func New(db *sql.DB, engine Engine, images *registry.Images, jobs *platform.Jobs) *Service {
	return &Service{db: db, engine: engine, images: images, jobs: jobs}
}

var (
	validName   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`)
	validID     = regexp.MustCompile(`^[a-f0-9]{64}$`)
	validPath   = regexp.MustCompile(`^/[A-Za-z0-9/_./~-]{0,250}$`)
	errConflict = errors.New("application revision or state changed")
	errInvalid  = errors.New("invalid application settings")
)

func defaults(c *Config) {
	if c.PullPolicy == "" {
		c.PullPolicy = "if-missing"
	}
	if c.Restart == "" {
		c.Restart = "unless-stopped"
	}
}
func (s *Service) validate(ctx context.Context, c Config) error {
	if c.PullPolicy != "never" && c.PullPolicy != "always" && c.PullPolicy != "if-missing" {
		return errInvalid
	}
	if c.Restart != "no" && c.Restart != "always" && c.Restart != "unless-stopped" && c.Restart != "on-failure" {
		return errInvalid
	}
	if c.Port <= 0 || c.Port > 65535 || c.HostPort != 0 && (c.HostPort < 1024 || c.HostPort > 65535) || c.Memory != 0 && (c.Memory < 6<<20 || c.Memory > 1<<40) || c.CPUs < 0 || c.CPUs > 256_000_000_000 {
		return errInvalid
	}
	if len(c.Image) == 0 || len(c.Image) > 255 || !validID.MatchString(c.NetworkID) {
		return errInvalid
	}
	if c.Health.Path != "" && (!validPath.MatchString(c.Health.Path) || strings.HasPrefix(c.Health.Path, "//") || c.Health.Timeout < 1 || c.Health.Timeout > 60) {
		return errInvalid
	}
	if h := c.DockerHealth; h != nil && (!validPath.MatchString(h.Path) || strings.HasPrefix(h.Path, "//") || h.Timeout < 1 || h.Timeout > 30) {
		return errInvalid
	}
	network, err := s.engine.Network(ctx, c.NetworkID)
	if err != nil {
		return err
	}
	if network.ID != c.NetworkID || network.Driver != "bridge" || network.Scope != "local" || network.Name == "bridge" {
		return errInvalid
	}
	return s.checkDomains(ctx, c)
}

const appColumns = "id,name,revision,config,COALESCE(active_deployment,''),created_at"
const deploymentColumns = "id,app_id,job_id,revision,image_id,digest,container_id,state,created_at,config,proxy_revision,dns_status,certificate_status"

type rowScanner interface{ Scan(...any) error }

func readApp(r rowScanner) (App, error) {
	var a App
	var raw []byte
	var at int64
	err := r.Scan(&a.ID, &a.Name, &a.Revision, &raw, &a.Active, &at)
	if err == nil {
		err = json.Unmarshal(raw, &a.Config)
	}
	a.CreatedAt = time.Unix(at, 0).UTC()
	return a, err
}
func readDeployment(r rowScanner) (Deployment, error) {
	var d Deployment
	var raw []byte
	var at int64
	err := r.Scan(&d.ID, &d.AppID, &d.JobID, &d.Revision, &d.ImageID, &d.Digest, &d.ContainerID, &d.State, &at, &raw, &d.ProxyRevision, &d.DNSStatus, &d.CertificateStatus)
	if err == nil {
		err = json.Unmarshal(raw, &d.Config)
	}
	d.CreatedAt = time.Unix(at, 0).UTC()
	return d, err
}
func (s *Service) app(ctx context.Context, id string) (App, error) {
	return readApp(s.db.QueryRowContext(ctx, "SELECT "+appColumns+" FROM apps WHERE id=?", id))
}
func (s *Service) deployRecord(ctx context.Context, id string) (Deployment, error) {
	return readDeployment(s.db.QueryRowContext(ctx, "SELECT "+deploymentColumns+" FROM deployments WHERE id=?", id))
}
func (s *Service) Register(r chi.Router) {
	r.Get("/apps", s.list)
	r.Post("/apps", s.create)
	r.Get("/apps/{id}", s.get)
	r.Post("/apps/env/import", s.importEnv)
	r.Get("/apps/{id}/secrets", s.listSecrets)
	r.Post("/apps/{id}/secrets", s.createSecret)
	r.Post("/apps/{id}/duplicate", s.duplicate)
	r.Patch("/apps/{id}", func(w http.ResponseWriter, r *http.Request) { s.prepareConfig(w, r, true) })
	r.Post("/apps/{id}/config-preview", func(w http.ResponseWriter, r *http.Request) { s.prepareConfig(w, r, false) })
	r.Post("/apps/preview", s.preview)
	r.Get("/apps/{id}/deployments", s.history)
	r.Post("/apps/{id}/deployments", s.deploy)
	r.Post("/apps/{id}/deployment-preview", s.releasePreview)
	r.Post("/apps/{id}/delete-preview", s.deletePreview)
	r.Post("/apps/{id}/delete", s.deleteApp)
	r.Post("/deployments/{id}/rollback", s.rollback)
}

type draft struct {
	Name   string `json:"name"`
	Config Config `json:"config"`
}

func (s *Service) preview(w http.ResponseWriter, r *http.Request) {
	var in draft
	if !platform.Decode(w, r, &in) {
		return
	}
	defaults(&in.Config)
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if !validName.MatchString(in.Name) {
		problem(w, r, errInvalid)
		return
	}
	if err := s.validate(ctx, in.Config); err != nil {
		problem(w, r, err)
		return
	}
	if _, _, err := s.workloadSettings(ctx, App{}, in.Config, false); err != nil {
		problem(w, r, err)
		return
	}
	image, err := s.images.Resolve(ctx, in.Config.imageRequest())
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"name": in.Name, "config": in.Config, "image": image})
}
func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	var in draft
	if !platform.Decode(w, r, &in) {
		return
	}
	defaults(&in.Config)
	if !validName.MatchString(in.Name) {
		problem(w, r, errInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if err := s.validate(ctx, in.Config); err != nil {
		problem(w, r, err)
		return
	}
	if _, _, err := s.workloadSettings(ctx, App{}, in.Config, false); err != nil {
		problem(w, r, err)
		return
	}
	a := App{ID: platform.RandomToken(), Name: in.Name, Revision: 1, Config: in.Config, CreatedAt: time.Now().UTC().Truncate(time.Second)}
	raw, _ := json.Marshal(a.Config)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, "INSERT INTO apps(id,name,revision,config,registry_id,created_at) VALUES(?,?,?,?,NULLIF(?,''),?)", a.ID, a.Name, a.Revision, raw, a.Config.RegistryID, a.CreatedAt.Unix())
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = platform.Audit(ctx, tx, platform.Actor(ctx), "app.create", a.ID, "succeeded", w.Header().Get("X-Request-ID"), a.CreatedAt); err != nil {
		problem(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 201, a)
}
func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	a, err := s.app(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	items, inventoryErr := s.engine.Containers(r.Context())
	s.runtime(r.Context(), &a, containerIndex(items), inventoryErr)
	if a.Active != "" {
		current, err := s.deployRecord(r.Context(), a.Active)
		if err != nil {
			problem(w, r, err)
			return
		}
		a.Endpoint = "http://" + a.Name + "-" + a.ID[:8] + ":" + strconv.Itoa(current.Config.Port)
		if current.Config.HostPort != 0 {
			a.Endpoint = "http://127.0.0.1:" + strconv.Itoa(current.Config.HostPort)
		}
		if domains := current.Config.Domains; domains != nil {
			scheme := "https"
			if domains.TLS == "http" {
				scheme = "http"
			}
			a.Endpoint = scheme + "://" + domains.Domain
			a.DNSStatus = current.DNSStatus
			a.CertificateStatus = current.CertificateStatus
		}
	}
	platform.JSON(w, 200, a)
}
func page(r *http.Request) (int, string, error) {
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			return 0, "", errInvalid
		}
		limit = n
	}
	cursor := r.URL.Query().Get("cursor")
	if cursor != "" && !validID.MatchString(cursor) {
		return 0, "", errInvalid
	}
	return limit, cursor, nil
}
func listRows[T any](w http.ResponseWriter, r *http.Request, rows *sql.Rows, limit int, read func(rowScanner) (T, error), id func(T) string) {
	defer rows.Close()
	items := make([]T, 0, limit+1)
	for rows.Next() {
		item, err := read(rows)
		if err != nil {
			problem(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		problem(w, r, err)
		return
	}
	next := ""
	if len(items) > limit {
		next = id(items[limit-1])
		items = items[:limit]
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	limit, cursor, err := page(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	rows, err := s.db.QueryContext(r.Context(), "SELECT "+appColumns+" FROM apps WHERE id>? ORDER BY id LIMIT ?", cursor, limit+1)
	if err != nil {
		problem(w, r, err)
		return
	}
	items := make([]App, 0, limit+1)
	for rows.Next() {
		item, err := readApp(rows)
		if err != nil {
			rows.Close()
			problem(w, r, err)
			return
		}
		items = append(items, item)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		problem(w, r, err)
		return
	}
	next := ""
	if len(items) > limit {
		next = items[limit-1].ID
		items = items[:limit]
	}
	containers, inventoryErr := s.engine.Containers(r.Context())
	index := containerIndex(containers)
	for i := range items {
		s.runtime(r.Context(), &items[i], index, inventoryErr)
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func (s *Service) history(w http.ResponseWriter, r *http.Request) {
	limit, cursor, err := page(r)
	if err != nil {
		problem(w, r, err)
		return
	}
	rows, err := s.db.QueryContext(r.Context(), "SELECT "+deploymentColumns+" FROM deployments WHERE app_id=? AND (?='' OR rowid<(SELECT rowid FROM deployments WHERE id=? AND app_id=?)) ORDER BY rowid DESC LIMIT ?", chi.URLParam(r, "id"), cursor, cursor, chi.URLParam(r, "id"), limit+1)
	if err != nil {
		problem(w, r, err)
		return
	}
	listRows(w, r, rows, limit, readDeployment, func(d Deployment) string { return d.ID })
}

type deployInput struct {
	Mode            string `json:"mode,omitempty"`
	SourceID        string `json:"sourceId,omitempty"`
	ConfirmDowntime bool   `json:"confirmDowntime,omitempty"`
	Revision        int    `json:"expectedRevision"`
	ExpectedDigest  string `json:"expectedDigest,omitempty"`
}

func (s *Service) deploy(w http.ResponseWriter, r *http.Request) {
	var in deployInput
	if !platform.Decode(w, r, &in) {
		return
	}
	if in.Revision < 1 || len(in.ExpectedDigest) > 71 {
		problem(w, r, errInvalid)
		return
	}
	id := chi.URLParam(r, "id")
	if !validID.MatchString(id) {
		problem(w, r, sql.ErrNoRows)
		return
	}
	platform.Queue(w, r, s.jobs, "app.deploy", "app:"+id, in)
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := details(err)
	platform.Problem(w, r, status, code, message)
}
func details(err error) (int, string, string) {
	var constraint interface{ Code() int }
	switch {
	case errors.Is(err, errPublication):
		return 422, "publication_unavailable", "Check the Caddy configuration and choose a bridge shared with Caddy."
	case errors.Is(err, errInvalid):
		return 422, "invalid_application", "Check the application settings and selected bridge network."
	case errors.Is(err, sql.ErrNoRows):
		return 404, "application_not_found", "The application or deployment no longer exists."
	case errors.Is(err, errConflict) || errors.Is(err, docker.ErrConflict) || errors.As(err, &constraint) && constraint.Code()&255 == 19:
		return 409, "application_conflict", "The application, deployment, or Docker resource changed or is in use."
	default:
		return registry.ErrorInfo(err)
	}
}
