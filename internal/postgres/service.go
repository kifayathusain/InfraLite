package postgres

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type discovery interface {
	Containers(context.Context) ([]docker.Container, error)
	Logs(context.Context, string, docker.LogOptions) (docker.LogSource, error)
}

type Service struct {
	db          *sql.DB
	secrets     platform.Secrets
	engine      discovery
	jobs        *platform.Jobs
	provisioner provisionEngine
	reauth      passwordCheck
	pgAdmin     string
}

func New(db *sql.DB, secrets platform.Secrets, engine discovery, jobs *platform.Jobs) *Service {
	provisioner, _ := engine.(provisionEngine)
	return &Service{db: db, secrets: secrets, engine: engine, jobs: jobs, provisioner: provisioner}
}

type Instance struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Endpoint
	ContainerID string    `json:"containerId,omitempty"`
	PrivateName string    `json:"privateName,omitempty"`
	CreatedAt   time.Time `json:"createdAt"`
	identity    string
	secret      string
}

type registration struct {
	Name string `json:"name"`
	Endpoint
	ContainerID string `json:"containerId,omitempty"`
	Password    string `json:"password"`
}

const instanceColumns = "id,name,host,port,maintenance,username,tls,container_id,cluster_identity,secret_id,created_at,private_name"

type scanner interface{ Scan(...any) error }

func scanInstance(row scanner) (Instance, error) {
	var i Instance
	var created int64
	err := row.Scan(&i.ID, &i.Name, &i.Host, &i.Port, &i.Maintenance, &i.User, &i.TLS, &i.ContainerID, &i.identity, &i.secret, &created, &i.PrivateName)
	i.CreatedAt = time.Unix(created, 0).UTC()
	return i, err
}

func (s *Service) instance(ctx context.Context, id string) (Instance, error) {
	return scanInstance(s.db.QueryRowContext(ctx, "SELECT "+instanceColumns+" FROM postgres_instances WHERE id=?", id))
}

func instancePurpose(id string) string { return "postgres/instance/" + id }

func (s *Service) open(ctx context.Context, i Instance, database string) (*pgx.Conn, error) {
	return s.openWithNotices(ctx, i, database, nil)
}

func (s *Service) openWithNotices(ctx context.Context, i Instance, database string, notices pgconn.NoticeHandler) (*pgx.Conn, error) {
	endpoint, err := s.liveEndpoint(ctx, i)
	if err != nil {
		return nil, err
	}
	pw, err := s.secrets.Open(ctx, s.db, i.secret, instancePurpose(i.ID))
	if err != nil {
		return nil, err
	}
	defer clear(pw)
	return endpoint.connectWithNotices(ctx, string(pw), database, notices)
}

func (s *Service) liveEndpoint(ctx context.Context, i Instance) (Endpoint, error) {
	if i.PrivateName != "" {
		if s.provisioner == nil {
			return Endpoint{}, errUnavailable
		}
		var network string
		if err := s.db.QueryRowContext(ctx, "SELECT network_id FROM postgres_provisioning WHERE job_id=? AND state='ready'", i.ID).Scan(&network); err != nil {
			return Endpoint{}, err
		}
		host, err := s.provisioner.PostgresAddress(ctx, docker.WorkloadIdentity{AppID: i.ID, DeploymentID: i.ID, ContainerID: i.ContainerID}, network)
		if err != nil || !privateHost(host) {
			return Endpoint{}, errUnavailable
		}
		i.Host = host
	}
	return i.Endpoint, nil
}

func (s *Service) Register(r chi.Router) {
	r.Get("/instances", s.list)
	r.Get("/instances/candidates", s.candidates)
	r.Post("/instances", s.register)
	r.Post("/instances/provision", s.provision)
	r.Get("/instances/{id}", s.detail)
	r.Get("/instances/{id}/logs", s.logs)
	s.dbRoutes(r)
	s.roleRoutes(r)
	r.Post("/instances/{id}/connections", s.connections)
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	limit := 50
	cursor := r.URL.Query().Get("cursor")
	if n := r.URL.Query().Get("limit"); n != "" {
		value, err := strconv.Atoi(n)
		if err != nil || value < 1 || value > 200 {
			replyError(w, r, errInvalid)
			return
		}
		limit = value
	}
	if cursor != "" && !dockerID.MatchString(cursor) {
		replyError(w, r, errInvalid)
		return
	}
	rows, err := s.db.QueryContext(r.Context(), "SELECT "+instanceColumns+" FROM postgres_instances WHERE id>? ORDER BY id LIMIT ?", cursor, limit+1)
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer rows.Close()
	items := []Instance{}
	for rows.Next() {
		item, err := scanInstance(rows)
		if err != nil {
			replyError(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		replyError(w, r, err)
		return
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		next = items[len(items)-1].ID
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}

type candidate struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image"`
	State string `json:"state"`
}

func postgresImage(image string) bool {
	image = strings.TrimPrefix(strings.TrimPrefix(image, "docker.io/"), "library/")
	return image == "postgres" || strings.HasPrefix(image, "postgres:") || strings.HasPrefix(image, "postgres@")
}

func (s *Service) discover(ctx context.Context) ([]candidate, error) {
	result := []candidate{}
	if s.engine == nil {
		return result, nil
	}
	items, err := s.engine.Containers(ctx)
	if err != nil {
		return nil, errUnavailable
	}
	for _, c := range items {
		if postgresImage(c.Image) && dockerID.MatchString(c.ID) && len(result) < 200 {
			result = append(result, candidate{ID: c.ID, Name: c.Name, Image: c.Image, State: c.State})
		}
	}
	return result, nil
}

func (s *Service) candidates(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 5*time.Second)
	defer done()
	items, err := s.discover(ctx)
	if err != nil {
		replyError(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
}

func (s *Service) register(w http.ResponseWriter, r *http.Request) {
	if s.engine == nil {
		replyError(w, r, errUnavailable)
		return
	}
	var in registration
	if !platform.Decode(w, r, &in) {
		return
	}
	ctx, done := context.WithTimeout(r.Context(), 10*time.Second)
	defer done()
	result, err := s.add(ctx, platform.Actor(ctx), w.Header().Get("X-Request-ID"), in)
	if err != nil {
		replyError(w, r, err)
		return
	}
	platform.JSON(w, 201, result)
}

func (s *Service) logs(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 5*time.Second)
	defer done()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	if i.ContainerID == "" || s.engine == nil {
		platform.JSON(w, 200, map[string]any{"items": []string{}, "available": false})
		return
	}
	source, err := s.engine.Logs(ctx, i.ContainerID, docker.LogOptions{Tail: 60, Stream: "stderr"})
	if err != nil {
		replyError(w, r, errUnavailable)
		return
	}
	defer source.Body.Close()
	content, err := io.ReadAll(io.LimitReader(docker.LogReader(source), 64<<10))
	if err != nil {
		replyError(w, r, errUnavailable)
		return
	}
	events := []string{}
	for _, line := range strings.Split(string(content), "\n") {
		for _, level := range []string{"LOG", "WARNING", "ERROR", "FATAL", "PANIC"} {
			if strings.Contains(line, " "+level+":") {
				events = append(events, level)
				break
			}
		}
	}
	platform.JSON(w, 200, map[string]any{"items": events, "available": true})
}

func (s *Service) add(ctx context.Context, actor, requestID string, in registration) (Instance, error) {
	i := Instance{ID: platform.RandomToken(), Name: in.Name, Endpoint: in.Endpoint, ContainerID: in.ContainerID, CreatedAt: time.Now().UTC()}
	i.Host = strings.ToLower(i.Host)
	if i.Port == 0 {
		i.Port = 5432
	}
	if i.Maintenance == "" {
		i.Maintenance = "postgres"
	}
	if i.TLS == "" {
		i.TLS = "verify-full"
	}
	if !namePattern.MatchString(i.Name) || !i.Endpoint.valid() || len(in.Password) == 0 || len(in.Password) > 1024 || strings.ContainsRune(in.Password, 0) {
		return Instance{}, errInvalid
	}
	if i.ContainerID != "" {
		items, err := s.discover(ctx)
		if err != nil {
			return Instance{}, err
		}
		found := false
		for _, item := range items {
			found = found || item.ID == i.ContainerID
		}
		if !found {
			return Instance{}, errInvalid
		}
	}
	sealed, err := s.secrets.Seal(instancePurpose(i.ID), []byte(in.Password))
	if err != nil {
		return Instance{}, err
	}
	conn, err := i.Endpoint.connect(ctx, in.Password, "")
	if err != nil {
		return Instance{}, err
	}
	_, i.identity, err = observe(ctx, conn)
	closeConnection(conn)
	if err != nil {
		return Instance{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Instance{}, err
	}
	defer tx.Rollback()
	if err = sealed.Insert(ctx, tx); err != nil {
		return Instance{}, err
	}
	i.secret = sealed.ID
	_, err = tx.ExecContext(ctx, "INSERT INTO postgres_instances("+instanceColumns+") VALUES(?,?,?,?,?,?,?,?,?,?,?,?)",
		i.ID, i.Name, i.Host, i.Port, i.Maintenance, i.User, i.TLS, i.ContainerID, i.identity, i.secret, i.CreatedAt.Unix(), i.PrivateName)
	if err != nil {
		var present int
		if tx.QueryRowContext(ctx, "SELECT count(*) FROM postgres_instances WHERE name=? OR (host=? AND port=?)", i.Name, i.Host, i.Port).Scan(&present) == nil && present > 0 {
			return Instance{}, errConflict
		}
		return Instance{}, err
	}
	if err = platform.Audit(ctx, tx, actor, "postgres.register", i.ID, "succeeded", requestID, i.CreatedAt); err != nil {
		return Instance{}, err
	}
	return i, tx.Commit()
}

func (s *Service) detail(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 9*time.Second)
	defer done()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	conn, err := s.open(ctx, i, "")
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer closeConnection(conn)
	c, identity, err := observe(ctx, conn)
	if err != nil {
		replyError(w, r, err)
		return
	}
	if i.identity != "" && i.identity != identity {
		replyError(w, r, errConflict)
		return
	}
	platform.JSON(w, 200, map[string]any{"instance": i, "capabilities": c})
}

func replyError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		platform.Problem(w, r, 404, "postgres_missing", "The PostgreSQL resource was not found.")
	case errors.Is(err, errInvalid):
		platform.Problem(w, r, 422, "postgres_invalid", "Check the name, endpoint, credentials and connection options.")
	case errors.Is(err, errDenied):
		platform.Problem(w, r, 403, "postgres_denied", "PostgreSQL declined authentication or permission.")
	case errors.Is(err, errConflict):
		platform.Problem(w, r, 409, "postgres_conflict", "The resource already exists, changed identity or has active dependencies.")
	case errors.Is(err, platform.ErrKeyUnavailable):
		platform.Problem(w, r, 503, "postgres_key", "Configure the InfraLite master key to use PostgreSQL credentials.")
	default:
		platform.Problem(w, r, 503, "postgres_unavailable", "The PostgreSQL operation could not be verified.")
	}
}
