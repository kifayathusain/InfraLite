package docker

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Lifecycle interface {
	Change(context.Context, string, Change) error
	Stats(context.Context, string) (Stats, error)
	Logs(context.Context, string, LogOptions) (LogSource, error)
}
type Change struct {
	Action            string  `json:"action"`
	ExpectedRevision  string  `json:"expectedRevision"`
	Confirmation      string  `json:"confirmation,omitempty"`
	ConfirmName       string  `json:"confirmName,omitempty"`
	RestartPolicy     *string `json:"restartPolicy,omitempty"`
	RestartRetries    int     `json:"restartRetries,omitempty"`
	MemoryBytes       *int64  `json:"memoryBytes,omitempty"`
	NanoCPUs          *int64  `json:"nanoCpus,omitempty"`
	RouteConfirmation string  `json:"routeConfirmation,omitempty"`
	RemoveRoutes      bool    `json:"removeRoutes,omitempty"`
	NetworkID         string  `json:"networkId,omitempty"`
}
type Stats struct {
	CPUPercent  *float64  `json:"cpuPercent"`
	MemoryBytes uint64    `json:"memoryBytes"`
	MemoryLimit uint64    `json:"memoryLimit"`
	Network     Traffic   `json:"network"`
	SampledAt   time.Time `json:"sampledAt"`
}

var errForbidden = errors.New("operation is not allowed")
var errState = errors.New("manager state unavailable")

func (s *Service) EnableLifecycle(db *sql.DB, lifecycle Lifecycle, auth *platform.Auth, logger func(error)) *platform.Jobs {
	s.db = db
	s.lifecycle = lifecycle
	s.auth = auth
	s.confirmKey = platform.RandomToken()
	s.logSlots = make(chan struct{}, 4)
	s.jobs = platform.NewJobs(db, s.execute, logger)
	s.jobs.Observe = s.observeInterrupted
	return s.jobs
}

func (s *Service) registerLifecycle(r chi.Router) {
	r.Post("/containers/{id}/actions", s.action)
	r.Post("/containers/bulk-actions", s.bulk)
	r.Post("/containers/{id}/adoption-preview", s.adoptionPreview)
	r.Post("/containers/{id}/adopt", s.adopt)
	r.Post("/containers/{id}/release", s.releaseControl)
	r.Post("/containers/{id}/remove-preview", s.removePreview)
	r.Get("/containers/{id}/stats", s.stats)
	r.Get("/containers/{id}/logs", s.logs)
	s.jobs.Register(r, s.auth)
}

func (s *Service) ownership(ctx context.Context, c Container) (Container, error) {
	if s.db == nil || !c.adoptable() || c.Ownership != "discovered" {
		return c, nil
	}
	var mode, baseline string
	err := s.db.QueryRowContext(ctx, "SELECT owner,baseline FROM resources WHERE id=?", c.ID).Scan(&mode, &baseline)
	if errors.Is(err, sql.ErrNoRows) {
		return c, nil
	}
	if err != nil {
		return c, errState
	}
	c.Ownership = mode
	c.CanRelease = true
	if mode == "managed" && baseline != "" && baseline != configRevision(c) && baseline != adoptionRevision(c) {
		c.Ownership = "drifted"
	}
	return c, nil
}

func configRevision(c Container) string {
	return digest([]any{c.RestartPolicy, c.RestartRetries, c.MemoryBytes, c.memorySwap, c.NanoCPUs})
}
func digest(value any) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
func revision(c Container) string {
	return digest([]any{c.ID, c.Name, c.State, c.StartedAt, c.Ownership, adoptionRevision(c), c.appID, c.deploymentID, c.ComposeProject, c.ComposeService})
}
func (s *Service) current(ctx context.Context, id string) (Container, error) {
	if !containerID.MatchString(id) {
		return Container{}, ErrMissing
	}
	c, err := s.inventory.Container(ctx, id)
	if err != nil {
		return c, err
	}
	if c.ID != id {
		return Container{}, ErrMissing
	}
	c, err = s.ownership(ctx, c)
	c.CanManage = c.adoptable()
	if c.compose() && c.Ownership == "discovered" && s.db != nil {
		c.Ownership = "compose"
		_ = s.db.QueryRowContext(ctx, "SELECT id FROM projects WHERE name=?", c.ComposeProject).Scan(&c.ProjectID)
	}
	c.Revision = revision(c)
	return c, err
}
func (s *Service) listContainers(ctx context.Context) ([]Container, error) {
	items, err := s.inventory.Containers(ctx)
	if err != nil || s.db == nil {
		return items, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT id,owner FROM resources")
	if err != nil {
		return nil, errState
	}
	defer rows.Close()
	s.samples.Lock()
	usage := map[string]*Stats{}
	for _, row := range s.samples.consumers {
		usage[row.ID] = row.Stats
	}
	s.samples.Unlock()
	names := map[string]string{}
	for rows.Next() {
		var id, owner string
		if rows.Scan(&id, &owner) != nil {
			return nil, errState
		}
		names[id] = owner
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	projects := map[string]string{}
	projectRows, err := s.db.QueryContext(ctx, "SELECT name,id FROM projects")
	if err != nil {
		return nil, errState
	}
	defer projectRows.Close()
	for projectRows.Next() {
		var name, id string
		if projectRows.Scan(&name, &id) != nil {
			return nil, errState
		}
		projects[name] = id
	}
	if err := projectRows.Err(); err != nil {
		return nil, errState
	}
	projectRows.Close()
	for i := range items {
		c := &items[i]
		c.Usage = usage[c.ID]
		if owner := names[c.ID]; c.adoptable() && c.Ownership == "discovered" && owner != "" {
			c.Ownership = owner
		}
		if c.compose() && c.Ownership == "discovered" {
			c.Ownership = "compose"
			c.ProjectID = projects[c.ComposeProject]
		}
		c.CanManage = c.adoptable()
		c.CanRelease = c.adoptable() && names[c.ID] != ""
		c.Capabilities = s.capabilities(ctx, *c, false)
	}

	return items, nil
}

func (s *Service) signature(expires int64, values ...string) string {
	data, _ := json.Marshal(append([]string{strconv.FormatInt(expires, 10)}, values...))
	hash := hmac.New(sha256.New, []byte(s.confirmKey))
	hash.Write(data)
	return hex.EncodeToString(hash.Sum(nil))
}
func (s *Service) confirmation(values ...string) string {
	expiry := time.Now().Add(2 * time.Minute).Unix()
	return fmt.Sprintf("%d.%s", expiry, s.signature(expiry, values...))
}
func (s *Service) confirmed(token string, values ...string) bool {
	value, mac, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	expires, err := strconv.ParseInt(value, 10, 64)
	return err == nil && time.Now().Unix() < expires && hmac.Equal([]byte(mac), []byte(s.signature(expires, values...)))
}
func (s *Service) removePreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	c, err := s.actionContainer(ctx, chi.URLParam(r, "id"), chi.URLParam(r, "appId"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if err := s.validateRemoval(ctx, c); err != nil {
		problem(w, r, err)
		return
	}
	var routes []ContainerRoute
	routesAvailable := true
	if s.containerRoutes != nil {
		routes, err = s.containerRoutes(ctx, c)
		routesAvailable = err == nil
	}
	token := s.confirmation(platform.Actor(ctx), "remove", c.ID, c.Revision)
	var routeConfirmation string
	if routesAvailable && slices.ContainsFunc(routes, func(route ContainerRoute) bool { return route.Removable }) {
		routeConfirmation = s.confirmation(platform.Actor(ctx), "remove-routes", c.ID, c.Revision, digest(routes))
	}
	loss := "The container and its writable layer will be removed. Attached volumes, bind mounts and the image will be preserved."
	if c.State == "running" {
		loss = "Stopping the container will interrupt its service. " + loss
	}
	platform.JSON(w, 200, map[string]any{"confirmation": token, "expectedRevision": c.Revision, "id": c.ID, "name": c.Name, "mounts": c.Mounts, "image": c.Image, "state": c.State, "ports": c.Ports, "appId": c.AppID, "routes": routes, "routeConfirmation": routeConfirmation, "routesAvailable": routesAvailable, "loss": loss})
}

func validChange(a Change) bool {
	if (a.RemoveRoutes || a.RouteConfirmation != "") && a.Action != "remove" {
		return false
	}
	if len(a.ExpectedRevision) != 64 || len(a.Confirmation) > 128 || len(a.RouteConfirmation) > 128 || len(a.ConfirmName) > 256 {
		return false
	}
	switch a.Action {
	case "start", "stop", "pause", "resume", "restart", "remove", "enable-control", "enable-management", "refresh-baseline", "release-control":
		return a.RestartPolicy == nil && a.MemoryBytes == nil && a.NanoCPUs == nil && a.RestartRetries == 0 && a.NetworkID == ""

	case "connect", "disconnect":
		return containerID.MatchString(a.NetworkID) && a.RestartPolicy == nil && a.MemoryBytes == nil && a.NanoCPUs == nil && a.RestartRetries == 0
	case "update":
		if a.NetworkID != "" || a.RestartPolicy == nil && a.MemoryBytes == nil && a.NanoCPUs == nil {
			return false
		}
		if a.RestartPolicy != nil && !slices.Contains([]string{"no", "always", "unless-stopped", "on-failure"}, *a.RestartPolicy) {
			return false
		}
		if a.RestartRetries < 0 || a.RestartRetries > 100 || (a.RestartRetries != 0 && (a.RestartPolicy == nil || *a.RestartPolicy != "on-failure")) {
			return false
		}
		if a.MemoryBytes != nil && (*a.MemoryBytes < 6<<20 || *a.MemoryBytes > 1<<50) {
			return false
		}
		return a.NanoCPUs == nil || (*a.NanoCPUs >= 10_000_000 && *a.NanoCPUs <= 256_000_000_000)
	}
	return false
}
func (s *Service) validateChange(ctx context.Context, actor string, c Container, a Change) error {
	if c.Ownership == "self" {
		return errForbidden
	}
	if c.Revision != a.ExpectedRevision {
		return ErrConflict
	}
	switch a.Action {
	case "enable-control":
		if !c.adoptable() || c.Ownership != "discovered" {
			return ErrConflict
		}
		return nil
	case "enable-management":
		if !c.CanManage || (c.Ownership != "discovered" && c.Ownership != "operator-controlled") {
			return errForbidden
		}
		return nil
	case "refresh-baseline":
		if c.Ownership != "drifted" || !c.CanManage {
			return errForbidden
		}
		return nil
	case "release-control":
		if !c.CanRelease {
			return errForbidden
		}
		return nil
	case "remove":
		if a.RemoveRoutes && (s.containerRoutes == nil || s.removeContainerRoutes == nil) {
			return errForbidden
		}
		if a.RemoveRoutes {
			routes, err := s.containerRoutes(ctx, c)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(routes, func(route ContainerRoute) bool { return route.Removable }) || !s.confirmed(a.RouteConfirmation, actor, "remove-routes", c.ID, c.Revision, digest(routes)) {
				return ErrConflict
			}
		}
		if err := s.validateRemoval(ctx, c); err != nil {
			return err
		}
	case "update", "connect", "disconnect":
		if c.Ownership != "managed" || !c.adoptable() {
			return errForbidden
		}
	default:
		if err := s.validateRuntime(ctx, c, a.Action, true); err != nil {
			return err
		}
	}
	var allowed bool
	switch a.Action {
	case "start":
		allowed = c.State == "created" || c.State == "exited"
	case "stop", "pause", "restart":
		allowed = c.State == "running"
	case "resume":
		allowed = c.State == "paused"
	case "connect", "disconnect":
		if s.housekeeping == nil {
			return errForbidden
		}
		return s.validateNetworkChange(ctx, c, a)
	case "update":
		allowed = c.State == "running" || c.State == "exited" || c.State == "created"
	case "remove":
		allowed = c.Name == a.ConfirmName && s.confirmed(a.Confirmation, actor, "remove", c.ID, c.Revision)

	}
	if !allowed {
		return ErrConflict
	}
	return nil
}

func (s *Service) action(w http.ResponseWriter, r *http.Request) {
	var input Change
	if !platform.Decode(w, r, &input) {
		return
	}
	s.queueChange(w, r, chi.URLParam(r, "id"), input)
}

func (s *Service) queueChange(w http.ResponseWriter, r *http.Request, id string, input Change) {
	if !validChange(input) {
		platform.Problem(w, r, 422, "invalid_action", "Choose a valid action and supply its required fields.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	appID := chi.URLParam(r, "appId")
	target := id
	if appID != "" {
		target = "app:" + appID
	}
	if s.replay(w, r, "container."+input.Action, target, input) {
		return
	}
	c, err := s.actionContainer(ctx, id, appID)
	if err == nil {
		err = s.validateChange(ctx, platform.Actor(ctx), c, input)
	}
	if err != nil {
		problem(w, r, err)
		return
	}
	s.submit(w, r, "container."+input.Action, target, input)
}

func (s *Service) submit(w http.ResponseWriter, r *http.Request, operation, target string, payload any) {
	job, err := s.jobs.Submit(r.Context(), platform.Actor(r.Context()), operation, target, r.Header.Get("Idempotency-Key"), w.Header().Get("X-Request-ID"), payload)
	if err != nil {
		problem(w, r, err)
		return
	}
	accepted(w, job)
}
func (s *Service) replay(w http.ResponseWriter, r *http.Request, operation, target string, payload any) bool {
	job, found, err := s.jobs.Existing(r.Context(), platform.Actor(r.Context()), operation, target, r.Header.Get("Idempotency-Key"), payload)
	if err != nil {
		problem(w, r, err)
		return true
	}
	if found {
		accepted(w, job)
		return true
	}
	return false
}
func accepted(w http.ResponseWriter, job platform.Job) {
	w.Header().Set("Location", "/api/v1/jobs/"+job.ID)
	platform.JSON(w, 202, map[string]string{"jobId": job.ID, "state": job.State})
}

func (s *Service) execute(parent context.Context, job platform.Job) platform.JobResult {

	if !strings.HasPrefix(job.Operation, "container.") {
		if s.housekeeping == nil {
			return failed("Unknown operation.")
		}
		return s.executeHousekeeping(parent, job)
	}
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	var a Change
	if json.Unmarshal(job.Payload, &a) != nil || !validChange(a) {
		return failed("The recorded request is invalid.")
	}
	c, err := s.actionContainer(ctx, job.Target, appTarget(job.Target))
	if err == nil {
		err = s.validateChange(ctx, job.Actor, c, a)
	}
	if err != nil {
		return failed(safeError(err))
	}
	switch a.Action {
	case "enable-control", "enable-management", "refresh-baseline":
		owner := "operator-controlled"
		if a.Action != "enable-control" {
			owner = "managed"
		}
		baseline := adoptionRevision(c)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO resources(id,owner,baseline) VALUES(?,?,?)
   ON CONFLICT(id) DO UPDATE SET owner=excluded.owner,baseline=excluded.baseline`, c.ID, owner, baseline); err != nil {
			return failed("Could not save container ownership.")
		}
	case "release-control":
		if _, err := s.db.ExecContext(ctx, "DELETE FROM resources WHERE id=?", c.ID); err != nil {
			return failed("Could not release control.")
		}
	default:
		if err := s.applyChange(ctx, c, a, job); err != nil {
			if errors.Is(err, ErrUnavailable) {
				if a.RemoveRoutes {
					return review("Review Caddy revisions and the current container before retrying. Route cleanup or container removal could not be confirmed.")
				}
				return review("Docker did not confirm the result. Inspect the current container before retrying.")
			}
			return failed(safeError(err))
		}
		if a.Action == "update" || a.Action == "connect" || a.Action == "disconnect" {
			fresh, err := s.inventory.Container(ctx, c.ID)
			if err != nil || fresh.ID != c.ID {
				return review("Docker accepted the update. Reload the container to review its settings.")
			}
			if _, err := s.db.ExecContext(ctx, "UPDATE resources SET baseline=? WHERE id=? AND owner='managed'", adoptionRevision(fresh), c.ID); err != nil {
				return review("Docker accepted the update. The saved baseline could not be updated.")
			}
		}
		if a.Action == "remove" {
			if _, err := s.db.ExecContext(ctx, "DELETE FROM resources WHERE id=?", c.ID); err != nil {
				return review("The container was removed. Its saved ownership could not be cleared.")
			}
		}
	}
	return succeeded("Operation completed.")
}

func safeError(err error) string {
	switch {
	case errors.Is(err, ErrMissing):
		return "The resource no longer exists."
	case errors.Is(err, ErrConflict):
		return "Docker state changed. Refresh and try again."
	case errors.Is(err, ErrOwnership):
		return "Verify the active application deployment or review and import the Compose project before retrying."
	case errors.Is(err, errForbidden):
		return "This action is unavailable for the resource’s ownership."
	case errors.Is(err, platform.ErrJobConflict):
		return "A job is already queued for this target, or the request changed. Refresh before retrying."
	case errors.Is(err, errState):
		return "Manager state is unavailable."
	default:
		return "Docker is unavailable or did not accept the operation."
	}
}
func failed(message string) platform.JobResult {
	return platform.JobResult{State: "failed", Message: message}
}
func review(message string) platform.JobResult {
	return platform.JobResult{State: "needs_review", Message: message}
}
func succeeded(message string) platform.JobResult {
	return platform.JobResult{State: "succeeded", Message: message}
}

func (s *Service) stats(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	c, err := s.current(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if c.State != "running" {
		problem(w, r, ErrConflict)
		return
	}
	result, err := s.lifecycle.Stats(ctx, c.ID)
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, result)
}

func (s *Service) observeInterrupted(ctx context.Context, job platform.Job) string {
	if !strings.HasPrefix(job.Operation, "container.") {
		return ""
	}
	current, err := s.actionContainer(ctx, job.Target, appTarget(job.Target))
	if errors.Is(err, ErrMissing) {
		return "The container was absent when startup checked its ID."
	}
	if err != nil {
		return "Current container state was unavailable at startup."
	}
	switch current.State {
	case "created", "running", "paused", "restarting", "removing", "exited", "dead":
		return "Container state at startup: " + current.State + "."
	default:
		return "The container still existed at startup."
	}
}

func appTarget(target string) string {
	if id, ok := strings.CutPrefix(target, "app:"); ok {
		return id
	}
	return ""
}
