package compose

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Inventory interface {
	Containers(context.Context) ([]docker.Container, error)
}
type Service struct {
	mutations sync.Mutex
	key       string
	db        *sql.DB
	jobs      *platform.Jobs
	inventory Inventory
	routes    func(context.Context, docker.Container) ([]docker.ContainerRoute, error)
	runner    Runner
	root      string
}

func New(db *sql.DB, jobs *platform.Jobs, inventory Inventory, runner Runner, root string) *Service {
	s := &Service{db: db, jobs: jobs, inventory: inventory, runner: runner, key: platform.RandomToken()}
	if filepath.IsAbs(root) {
		if full, err := filepath.EvalSymlinks(root); err == nil {
			if info, err := os.Stat(full); err == nil && info.IsDir() && filepath.Dir(full) != full {
				s.root = full
			}
		}
	}
	return s
}

func (s *Service) ContainerRoutes(read func(context.Context, docker.Container) ([]docker.ContainerRoute, error)) {
	s.routes = read
}

type Project struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Ownership  string `json:"ownership"`
	Source     string `json:"source,omitempty"`
	Revision   int    `json:"revision,omitempty"`
	Created    bool   `json:"createdLocally,omitempty"`
	observed   []string
	Services   []ServiceView   `json:"services,omitempty"`
	Containers []ContainerView `json:"containers"`
}
type ContainerView struct {
	Protected bool   `json:"protected,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Service   string `json:"service"`
	State     string `json:"state"`
}
type stored struct {
	Project
	fingerprint string
}
type document struct {
	spec              spec
	file, fingerprint string
	containers        []ContainerView
}

const cols = "id,name,source,fingerprint,containers,created_locally,revision"

type scanner interface{ Scan(...any) error }

func scan(r scanner) (stored, error) {
	var p stored
	var raw []byte
	err := r.Scan(&p.ID, &p.Name, &p.Source, &p.fingerprint, &raw, &p.Created, &p.Revision)
	if err == nil {
		err = json.Unmarshal(raw, &p.observed)
	}
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	p.Ownership = "managed"
	return p, err
}
func (s *Service) get(ctx context.Context, id string) (stored, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+cols+" FROM projects WHERE id=?", id))
}
func (s *Service) Register(r chi.Router) {
	r.Get("/projects", s.list)
	r.Post("/projects", s.create)
	r.Post("/projects/import", s.importProject)
	r.Get("/projects/{id}/preview", s.preview)
	r.Patch("/projects/{id}", s.update)
	r.Post("/projects/{id}/refresh", s.refresh)
	r.Post("/projects/{id}/actions", s.action)
	r.Post("/projects/{id}/remove-preview", s.previewContainerRemoval)
	r.Post("/projects/{id}/remove", s.removeContainer)
}
func (s *Service) groups(ctx context.Context) (map[string][]ContainerView, error) {
	items, err := s.inventory.Containers(ctx)
	if err != nil {
		return nil, err
	}
	groups := map[string][]ContainerView{}
	for _, item := range items {
		if item.ComposeProject != "" {
			groups[item.ComposeProject] = append(groups[item.ComposeProject], ContainerView{ID: item.ID, Name: item.Name, Service: item.ComposeService, State: item.State, Protected: item.Ownership == "self" || item.Ownership == "application"})
		}
	}
	return groups, nil
}
func ids(items []ContainerView) []string {
	keys := make([]string, 0, len(items))
	for _, c := range items {
		keys = append(keys, c.ID)
	}
	sort.Strings(keys)
	return keys
}
func (s *Service) load(name, source string) (document, error) {
	if s.root == "" {
		return document{}, ErrUnavailable
	}
	file, err := under(s.root, source)
	if err != nil {
		return document{}, err
	}
	content, err := readFile(file)
	if err != nil {
		return document{}, err
	}
	configuration, fingerprint, err := parse(name, filepath.Dir(file), content)
	return document{spec: configuration, file: file, fingerprint: fingerprint}, err
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 7*time.Second)
	defer cancel()
	groups, engineErr := s.groups(ctx)
	if groups == nil {
		groups = map[string][]ContainerView{}
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			problem(w, r, ErrInvalid)
			return
		}
		limit = n
	}
	cursor := r.URL.Query().Get("cursor")
	if cursor != "" && !validName.MatchString(cursor) {
		problem(w, r, ErrInvalid)
		return
	}
	rows, err := s.db.QueryContext(ctx, "SELECT "+cols+" FROM projects")
	if err != nil {
		problem(w, r, err)
		return
	}
	all := []Project{}
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			rows.Close()
			problem(w, r, err)
			return
		}
		a.Containers = groups[a.Name]
		source, err := s.load(a.Name, a.Source)
		if err != nil || source.fingerprint != a.fingerprint || engineErr == nil && !slices.Equal(ids(a.Containers), a.observed) {
			a.Ownership = "drifted"
		}
		all = append(all, a.Project)
		delete(groups, a.Name)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		problem(w, r, err)
		return
	}
	for name, items := range groups {
		all = append(all, Project{Name: name, Ownership: "discovered", Containers: items})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	start := sort.Search(len(all), func(i int) bool { return all[i].Name > cursor })
	end := min(start+limit, len(all))
	next := ""
	if end < len(all) {
		next = all[end-1].Name
	}
	platform.JSON(w, 200, map[string]any{"items": all[start:end], "nextCursor": next, "composeAvailable": s.runner != nil && s.runner.Available(ctx), "approvedRoot": s.root, "rootConfigured": s.root != "", "inventoryAvailable": engineErr == nil})
}
func views(contents spec) []ServiceView {
	output := make([]ServiceView, 0, len(contents.Services))
	for name, svc := range contents.Services {
		v := ServiceView{Name: name, Image: svc.Image, Ports: svc.Ports, Volumes: svc.Volumes, Networks: svc.Networks}
		for key := range svc.Environment {
			v.EnvironmentKeys = append(v.EnvironmentKeys, key)
		}
		sort.Strings(v.EnvironmentKeys)
		output = append(output, v)
	}
	sort.Slice(output, func(i, j int) bool { return output[i].Name < output[j].Name })
	return output
}
func (s *Service) preview(w http.ResponseWriter, r *http.Request) {
	p, err := s.get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	doc, err := s.load(p.Name, p.Source)
	if err != nil {
		problem(w, r, err)
		return
	}
	p.Services = views(doc.spec)
	groups, err := s.groups(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	p.Containers = groups[p.Name]
	if doc.fingerprint != p.fingerprint || !slices.Equal(ids(p.Containers), p.observed) {
		p.Ownership = "drifted"
	}
	platform.JSON(w, 200, struct {
		Project
		Observed string `json:"observedRevision"`
	}{p.Project, s.observed(p, doc.fingerprint, p.Containers)})
}

type createInput struct {
	Preview  bool   `json:"preview,omitempty"`
	Observed string `json:"observedRevision,omitempty"`
	Name     string `json:"name"`
	Source   string `json:"source,omitempty"`
	Config   string `json:"config,omitempty"`
}

func (s *Service) create(w http.ResponseWriter, r *http.Request)        { s.save(w, r, true) }
func (s *Service) importProject(w http.ResponseWriter, r *http.Request) { s.save(w, r, false) }
func (s *Service) save(w http.ResponseWriter, r *http.Request, created bool) {
	if !s.hold(w, r) {
		return
	}
	defer s.mutations.Unlock()
	var in createInput
	if !platform.Decode(w, r, &in) {
		return
	}
	if created && (in.Preview || in.Observed != "") || !validName.MatchString(in.Name) || s.root == "" {
		problem(w, r, ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	groups, err := s.groups(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	grp := groups[in.Name]
	if created && len(grp) > 0 {
		problem(w, r, ErrDrift)
		return
	}
	var exists int
	if err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM projects WHERE name=?", in.Name).Scan(&exists); err != nil {
		problem(w, r, err)
		return
	}
	if exists != 0 {
		problem(w, r, ErrDrift)
		return
	}
	p := stored{Project: Project{ID: platform.RandomToken(), Name: in.Name, Revision: 1, Ownership: "managed", Created: created}}
	source := in.Source
	if created {
		dir, err := os.MkdirTemp(s.root, "infralite-project-")
		if err != nil {
			problem(w, r, err)
			return
		}
		file := filepath.Join(dir, "compose.yaml")
		if _, _, err = parse(in.Name, dir, []byte(in.Config)); err != nil {
			_ = os.Remove(dir)
			problem(w, r, err)
			return
		}
		if err = os.WriteFile(file, []byte(in.Config), 0600); err != nil {
			_ = os.Remove(dir)
			problem(w, r, err)
			return
		}
		source, _ = filepath.Rel(s.root, file)
	}
	d, err := s.load(in.Name, source)
	if err != nil {
		problem(w, r, err)
		return
	}
	if err = matches(d.spec, grp); err != nil {
		problem(w, r, err)
		return
	}
	p.Source, p.Containers, p.Services = source, grp, views(d.spec)
	if !created {
		observed := s.observed(stored{Project: Project{ID: in.Name + "/" + source}}, d.fingerprint, grp)
		if in.Preview {
			p.ID = ""
			p.Ownership = "external"
			platform.JSON(w, 200, struct {
				Project
				Observed string `json:"observedRevision"`
			}{p.Project, observed})
			return
		}
		if in.Observed != "" && in.Observed != observed {
			problem(w, r, ErrDrift)
			return
		}
	}
	encoded, _ := json.Marshal(ids(grp))
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO projects VALUES(?,?,?,?,?,?,1)", p.ID, p.Name, p.Source, d.fingerprint, encoded, p.Created); err != nil {
		problem(w, r, err)
		return
	}
	if err = platform.Audit(ctx, tx, platform.Actor(ctx), "compose.import", p.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
		problem(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 201, p.Project)
}
func matches(spec spec, items []ContainerView) error {
	for _, item := range items {
		if _, ok := spec.Services[item.Service]; !ok || item.Protected {
			return ErrDrift
		}
	}
	return nil
}

type actionInput struct {
	Service  string `json:"service,omitempty"`
	Action   string `json:"action"`
	Revision int    `json:"expectedRevision"`
}

func (s *Service) action(w http.ResponseWriter, r *http.Request) {
	if !s.hold(w, r) {
		return
	}
	defer s.mutations.Unlock()
	var body actionInput
	if !platform.Decode(w, r, &body) {
		return
	}
	if body.Action != "up" && body.Action != "stop" && body.Action != "start" && body.Action != "restart" || body.Revision < 1 {
		problem(w, r, ErrInvalid)
		return
	}
	id := chi.URLParam(r, "id")
	p, err := s.get(r.Context(), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	if p.Revision != body.Revision {
		problem(w, r, ErrDrift)
		return
	}
	platform.Queue(w, r, s.jobs, "compose.action", "compose:"+id, body)
}
func (s *Service) Execute(parent context.Context, job platform.Job) platform.JobResult {
	ctx, cancel := context.WithTimeout(parent, 3*time.Minute)
	defer cancel()
	s.mutations.Lock()
	defer s.mutations.Unlock()
	if job.Operation == "compose.remove" {
		return s.executeContainerRemoval(ctx, job)
	}
	var in actionInput
	if json.Unmarshal(job.Payload, &in) != nil {
		return platform.JobResult{State: "failed", Message: "Invalid Compose request."}
	}
	p, err := s.get(ctx, strings.TrimPrefix(job.Target, "compose:"))
	if err != nil || p.Revision != in.Revision {
		return platform.JobResult{State: "failed", Message: "The Compose project revision changed."}
	}
	d, err := s.load(p.Name, p.Source)
	groups, inventoryErr := s.groups(ctx)
	if err != nil || inventoryErr != nil || d.fingerprint != p.fingerprint || !slices.Equal(ids(groups[p.Name]), p.observed) || matches(d.spec, groups[p.Name]) != nil {
		return platform.JobResult{State: "failed", Message: "The Compose source or container identities changed. Review the project before applying changes."}
	}
	if s.runner == nil || !s.runner.Available(ctx) {
		return platform.JobResult{State: "failed", Message: "Compose v2 is unavailable for this local daemon."}
	}
	if len(p.observed) == 0 && in.Action != "up" {
		return platform.JobResult{State: "failed", Message: "The project has no existing containers."}
	}
	data, err := d.spec.effective()
	if err != nil {
		return platform.JobResult{State: "failed", Message: "The effective configuration could not be prepared."}
	}
	s.jobs.Progress(ctx, job.ID, "Applying the validated Compose configuration.")
	if in.Service != "" {
		cli, ok := s.runner.(*CLI)
		_, exists := d.spec.Services[in.Service]
		if !ok || !exists || !validName.MatchString(in.Service) || in.Action == "up" {
			return platform.JobResult{State: "failed", Message: "Invalid service operation."}
		}
		err = cli.apply(ctx, p.Name, filepath.Dir(d.file), in.Action, in.Service, data)
	} else {
		err = s.runner.Apply(ctx, p.Name, filepath.Dir(d.file), in.Action, data)
	}
	if err != nil {
		return platform.JobResult{State: "needs_review", Message: "Compose did not confirm the operation. Inspect the project before retrying."}
	}
	groups, err = s.groups(ctx)
	if err != nil {
		return platform.JobResult{State: "needs_review", Message: "Compose ran. Current container identities could not be saved."}
	}
	if matches(d.spec, groups[p.Name]) != nil {
		return platform.JobResult{State: "needs_review", Message: "Compose ran, and unrecognized project resources are present."}
	}
	encoded, _ := json.Marshal(ids(groups[p.Name]))
	update, err := s.db.ExecContext(ctx, "UPDATE projects SET containers=?,revision=revision+1 WHERE id=? AND revision=?", encoded, p.ID, p.Revision)
	if err != nil {
		return platform.JobResult{State: "needs_review", Message: "Compose ran. Project state could not be saved."}
	}
	if n, _ := update.RowsAffected(); n != 1 {
		return platform.JobResult{State: "needs_review", Message: "Compose ran. The saved project changed."}
	}
	return platform.JobResult{State: "succeeded", Message: "Compose operation completed."}
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		platform.Problem(w, r, 422, "unsafe_compose", "Use a supported Compose file inside the configured project root.")
	case errors.Is(err, ErrDrift), errors.Is(err, docker.ErrConflict):
		platform.Problem(w, r, 409, "project_drift", "The Compose source or project identities changed. Review the preview.")
	case errors.Is(err, ErrNotFound), errors.Is(err, docker.ErrMissing):
		platform.Problem(w, r, 404, "project_not_found", "The project is not imported.")
	default:
		platform.Problem(w, r, 503, "compose_unavailable", "Compose or the local Docker inventory is unavailable.")
	}
}

func (s *Service) Observe(ctx context.Context, job platform.Job) string {
	p, err := s.get(ctx, strings.TrimPrefix(job.Target, "compose:"))
	if err != nil {
		return "The Compose project could not be found."
	}
	d, err := s.load(p.Name, p.Source)
	groups, inventoryErr := s.groups(ctx)
	if err != nil || inventoryErr != nil {
		return "The current source or Docker project identities could not be verified."
	}
	if d.fingerprint != p.fingerprint || !slices.Equal(ids(groups[p.Name]), p.observed) || matches(d.spec, groups[p.Name]) != nil {
		return "The current source or container identity differs from the saved baseline."
	}
	return "The source fingerprint and container identities match the saved baseline."
}
