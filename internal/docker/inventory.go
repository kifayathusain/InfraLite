package docker

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

var (
	ErrMissing     = errors.New("resource missing")
	ErrUnavailable = errors.New("Docker unavailable")
	ErrConflict    = errors.New("resource changed")
	containerID    = regexp.MustCompile("^[a-f0-9]{64}$")
)

type Item struct {
	Scope        string `json:"scope,omitempty"`
	Architecture string `json:"architecture,omitempty"`
	OS           string `json:"os,omitempty"`
	identity     string
	eligible     bool
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Driver       string   `json:"driver,omitempty"`
	Created      string   `json:"created,omitempty"`
	SizeBytes    int64    `json:"sizeBytes,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	Digests      []string `json:"digests,omitempty"`
}

func (i Item) Key() string { return i.ID }

type Mount struct {
	Type        string `json:"type"`
	Name        string `json:"name,omitempty"`
	Destination string `json:"destination"`
	sourceID    string
	Writable    bool `json:"writable"`
}

type Container struct {
	Status         string   `json:"status,omitempty"`
	Ports          []string `json:"ports,omitempty"`
	Usage          *Stats   `json:"usage,omitempty"`
	appID          string
	deploymentID   string
	AppID          string            `json:"appId,omitempty"`
	ProjectID      string            `json:"projectId,omitempty"`
	Capabilities   map[string]string `json:"capabilities,omitempty"`
	StartedAt      string            `json:"startedAt,omitempty"`
	composeOwned   bool
	memorySwap     int64
	CanRelease     bool     `json:"canRelease,omitempty"`
	Revision       string   `json:"revision,omitempty"`
	CanManage      bool     `json:"canManage,omitempty"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Image          string   `json:"image"`
	ImageID        string   `json:"imageId"`
	State          string   `json:"state"`
	Health         string   `json:"health"`
	Ownership      string   `json:"ownership"`
	ComposeProject string   `json:"composeProject,omitempty"`
	ComposeService string   `json:"composeService,omitempty"`
	Mounts         []Mount  `json:"mounts"`
	NetworkIDs     []string `json:"networkIds"`
	RestartPolicy  string   `json:"restartPolicy,omitempty"`
	RestartRetries int      `json:"restartRetries,omitempty"`
	MemoryBytes    int64    `json:"memoryBytes,omitempty"`
	NanoCPUs       int64    `json:"nanoCpus,omitempty"`
	LogDriver      string   `json:"logDriver,omitempty"`
	eligible       bool
}

func (c Container) Key() string { return c.ID }

type Inventory interface {
	Containers(context.Context) ([]Container, error)
	Container(context.Context, string) (Container, error)
	Images(context.Context) ([]Item, error)
	Volumes(context.Context) ([]Item, error)
	Networks(context.Context) ([]Item, error)
}

type Service struct {
	samples               sampler
	lastConnection        time.Time
	appControl            OwnedControl
	composeControl        OwnedControl
	containerRoutes       func(context.Context, Container) ([]ContainerRoute, error)
	removeContainerRoutes func(context.Context, Container, platform.Job, []ContainerRoute) error
	housekeeping          Housekeeping
	cleanupImage          string
	db                    *sql.DB
	lifecycle             Lifecycle
	jobs                  *platform.Jobs
	auth                  *platform.Auth
	confirmKey            string
	logSlots              chan struct{}
	inventory             Inventory
	mode                  string
}

func NewService(inventory Inventory, mode string) *Service {
	return &Service{inventory: inventory, mode: mode}
}

func (s *Service) Register(r chi.Router) {
	r.Get("/containers", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		list(func(ctx context.Context) ([]Container, error) {
			items, err := s.listContainers(ctx)
			filtered := items[:0]
			search := strings.ToLower(strings.TrimSpace(query.Get("search")))
			for _, c := range items {
				if search != "" && !strings.Contains(strings.ToLower(strings.Join([]string{c.Name, c.Image, c.ID, c.ComposeProject}, " ")), search) {
					continue
				}
				if value := query.Get("state"); value != "" && value != c.State {
					continue
				}
				if value := query.Get("ownership"); value != "" && value != c.Ownership {
					continue
				}
				if value := query.Get("health"); value != "" && value != c.Health {
					continue
				}
				filtered = append(filtered, c)
			}
			return filtered, err
		})(w, r)
	})
	r.Get("/containers/{id}", s.containerDetail)
	r.Get("/images", list(s.inventory.Images))
	r.Get("/volumes", list(s.inventory.Volumes))
	r.Get("/networks", list(s.inventory.Networks))
	if s.lifecycle != nil {
		s.registerLifecycle(r)
		if s.housekeeping != nil {
			s.registerHousekeeping(r)
		}
	}
}

func list[T interface{ Key() string }](read func(context.Context) ([]T, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		limit := 50
		if value := r.URL.Query().Get("limit"); value != "" {
			n, err := strconv.Atoi(value)
			if err != nil || n < 1 || n > 200 {
				platform.Problem(w, r, 422, "invalid_limit", "Use a limit between 1 and 200.")
				return
			}
			limit = n
		}
		cursor := r.URL.Query().Get("cursor")
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		items, err := read(ctx)
		if err != nil {
			problem(w, r, err)
			return
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Key() < items[j].Key() })
		start := sort.Search(len(items), func(i int) bool { return items[i].Key() > cursor })
		end := min(start+limit, len(items))
		next := ""
		if end < len(items) {
			next = items[end-1].Key()
		}
		page := items[start:end]
		if page == nil {
			page = []T{}
		}
		platform.JSON(w, 200, map[string]any{"items": page, "nextCursor": next})
	}
}

func (s *Service) containerDetail(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !containerID.MatchString(id) {
		problem(w, r, ErrMissing)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	item, err := s.current(ctx, id)
	if err != nil {
		problem(w, r, err)
		return
	}
	if item.ID != id {
		problem(w, r, ErrMissing)
		return
	}
	item.Capabilities = s.capabilities(ctx, item, true)
	platform.JSON(w, 200, item)
}

func problem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrMissing):
		platform.Problem(w, r, 404, "resource_not_found", "The Docker resource no longer exists.")
	case errors.Is(err, platform.ErrJobConflict):
		platform.Problem(w, r, 409, "job_conflict", "The target or idempotency key is busy. Refresh before retrying.")
	case errors.Is(err, ErrOwnership):
		platform.Problem(w, r, 403, "ownership_check_failed", safeError(err))
	case errors.Is(err, errForbidden):
		platform.Problem(w, r, 403, "operation_forbidden", "This action is unavailable for the resource ownership.")
	case errors.Is(err, errState):
		platform.Problem(w, r, 503, "state_unavailable", "Manager state is unavailable.")
	case errors.Is(err, ErrConflict):
		platform.Problem(w, r, 409, "docker_conflict", "Docker state changed. Refresh before trying again.")
	default:
		platform.Problem(w, r, 503, "docker_unavailable", "Docker is unavailable. Check the configured local socket and its permissions.")
	}
}
