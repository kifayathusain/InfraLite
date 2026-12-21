package registry

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

var (
	ErrInvalid     = errors.New("invalid registry")
	ErrConflict    = errors.New("registry changed or is in use")
	ErrDenied      = errors.New("registry denied access")
	ErrUnavailable = errors.New("registry unavailable")
	ErrThrottled   = errors.New("registry throttled the request")
	ErrMissing     = errors.New("registry resource not found")
	hostPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)
	idPattern      = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type Credential struct {
	Username string `json:"username"`
	Password string `json:"password"`
}
type Record struct {
	ID                   string    `json:"id"`
	Name                 string    `json:"name"`
	Host                 string    `json:"host"`
	CredentialConfigured bool      `json:"credentialConfigured"`
	Revision             int       `json:"revision"`
	UpdatedAt            time.Time `json:"updatedAt"`
	secretID             string
}
type Prober interface {
	Probe(context.Context, string, Credential) error
}
type Service struct {
	db      *sql.DB
	secrets platform.Secrets
	allowed map[string]bool
	prober  Prober
}

func New(db *sql.DB, secrets platform.Secrets, allowed []string, prober Prober) (*Service, error) {
	hosts := map[string]bool{"docker.io": true, "ghcr.io": true}
	for _, h := range allowed {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		if !hostPattern.MatchString(h) || strings.Contains(h, "..") {
			return nil, ErrInvalid
		}
		hosts[h] = true
	}
	return &Service{db: db, secrets: secrets, allowed: hosts, prober: prober}, nil
}
func (s *Service) Allowed(host string) bool { return s.allowed[host] }
func (s *Service) Register(r chi.Router) {
	r.Get("/registries", s.list)
	r.Post("/registries", s.create)
	r.Get("/registries/{id}", s.get)
	r.Patch("/registries/{id}", s.update)
	r.Delete("/registries/{id}", s.remove)
	r.Post("/registries/{id}/test", s.test)
}

type scanner interface{ Scan(...any) error }

const columns = "id,name,host,COALESCE(secret_id,''),revision,updated_at"

func scan(row scanner) (Record, error) {
	var r Record
	var seconds int64
	err := row.Scan(&r.ID, &r.Name, &r.Host, &r.secretID, &r.Revision, &seconds)
	r.UpdatedAt = time.Unix(seconds, 0).UTC()
	r.CredentialConfigured = r.secretID != ""
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrMissing
	}
	return r, err
}
func (s *Service) Get(ctx context.Context, id string) (Record, error) {
	return scan(s.db.QueryRowContext(ctx, "SELECT "+columns+" FROM registries WHERE id=?", id))
}
func (s *Service) Credentials(ctx context.Context, id, host string) (Credential, error) {
	if !s.Allowed(host) {
		return Credential{}, ErrInvalid
	}
	if id == "" {
		return Credential{}, nil
	}
	r, err := s.Get(ctx, id)
	if err != nil {
		return Credential{}, err
	}
	if r.Host != host {
		return Credential{}, ErrInvalid
	}
	if r.secretID == "" {
		return Credential{}, nil
	}
	raw, err := s.secrets.Open(ctx, s.db, r.secretID, "registry/"+r.ID+"/"+r.Host)
	if err != nil {
		return Credential{}, err
	}
	defer clear(raw)
	var c Credential
	err = json.Unmarshal(raw, &c)
	return c, err
}

type input struct {
	Name             *string     `json:"name,omitempty"`
	Host             *string     `json:"host,omitempty"`
	Credentials      *Credential `json:"credentials,omitempty"`
	ClearCredentials bool        `json:"clearCredentials,omitempty"`
	ExpectedRevision int         `json:"expectedRevision,omitempty"`
}

func (s *Service) save(ctx context.Context, actor, requestID, id string, in input) (Record, error) {
	var item Record
	creating := id == ""
	if creating {
		item.ID = platform.RandomToken()
	} else {
		var err error
		item, err = s.Get(ctx, id)
		if err != nil {
			return item, err
		}
		if item.Revision != in.ExpectedRevision {
			return item, ErrConflict
		}
	}
	if in.Name != nil {
		item.Name = strings.TrimSpace(*in.Name)
	}
	if in.Host != nil {
		if !creating && *in.Host != item.Host {
			return item, ErrInvalid
		}
		item.Host = *in.Host
	}
	if item.Name == "" || len(item.Name) > 100 || !s.Allowed(item.Host) || in.ClearCredentials && in.Credentials != nil {
		return item, ErrInvalid
	}
	var sealed platform.EncryptedSecret
	old := item.secretID
	if in.Credentials != nil {
		if err := s.secrets.VerifyExisting(ctx, s.db); err != nil {
			return item, err
		}
		c := in.Credentials
		if len(c.Username) == 0 || len(c.Username) > 256 || len(c.Password) == 0 || len(c.Password) > 4096 || strings.ContainsAny(c.Username, ":\r\n") {
			return item, ErrInvalid
		}
		raw, err := json.Marshal(c)
		if err != nil {
			return item, err
		}
		sealed, err = s.secrets.Seal("registry/"+item.ID+"/"+item.Host, raw)
		clear(raw)
		if err != nil {
			return item, err
		}
		if old != "" {
			raw, err = s.secrets.Open(ctx, s.db, old, "registry/"+item.ID+"/"+item.Host)
			clear(raw)
			if err != nil {
				return item, err
			}
		}
		item.secretID = sealed.ID
	}
	if in.ClearCredentials {
		item.secretID = ""
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	if sealed.ID != "" {
		if err = sealed.Insert(ctx, tx); err != nil {
			return item, err
		}
	}
	var occupied int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM registries WHERE name=? AND id<>?", item.Name, item.ID).Scan(&occupied); err != nil {
		return item, err
	}
	if occupied != 0 {
		return item, ErrConflict
	}
	now := time.Now().UTC().Truncate(time.Second)
	if creating {
		_, err = tx.ExecContext(ctx, "INSERT INTO registries VALUES(?,?,?,NULLIF(?,''),1,?)", item.ID, item.Name, item.Host, item.secretID, now.Unix())
	} else {
		var result sql.Result
		result, err = tx.ExecContext(ctx, "UPDATE registries SET name=?,secret_id=NULLIF(?,''),revision=revision+1,updated_at=? WHERE id=? AND revision=?", item.Name, item.secretID, now.Unix(), id, in.ExpectedRevision)
		if err == nil {
			n, _ := result.RowsAffected()
			if n != 1 {
				return item, ErrConflict
			}
		}
	}
	if err != nil {
		return item, err
	}
	if old != "" && old != item.secretID {
		if _, err = tx.ExecContext(ctx, "DELETE FROM secrets WHERE id=?", old); err != nil {
			return item, err
		}
	}
	if err = platform.Audit(ctx, tx, actor, "registry.save", item.ID, "succeeded", requestID, now); err != nil {
		return item, err
	}
	if err = tx.Commit(); err != nil {
		return item, err
	}
	item.Revision++
	item.UpdatedAt = now
	item.CredentialConfigured = item.secretID != ""
	return item, nil
}
func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			Problem(w, r, ErrInvalid)
			return
		}
		limit = n
	}
	after := r.URL.Query().Get("cursor")
	if after != "" && !idPattern.MatchString(after) {
		Problem(w, r, ErrInvalid)
		return
	}
	rows, err := s.db.QueryContext(r.Context(), "SELECT "+columns+" FROM registries WHERE id>? ORDER BY id LIMIT ?", after, limit+1)
	if err != nil {
		Problem(w, r, err)
		return
	}
	defer rows.Close()
	items := make([]Record, 0, limit+1)
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			Problem(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		Problem(w, r, err)
		return
	}
	next := ""
	if len(items) > limit {
		next = items[limit-1].ID
		items = items[:limit]
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func (s *Service) get(w http.ResponseWriter, r *http.Request) {
	item, err := s.Get(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		Problem(w, r, err)
		return
	}
	platform.JSON(w, 200, item)
}
func (s *Service) create(w http.ResponseWriter, r *http.Request) { s.write(w, r, "", 201) }
func (s *Service) update(w http.ResponseWriter, r *http.Request) {
	s.write(w, r, chi.URLParam(r, "id"), 200)
}
func (s *Service) write(w http.ResponseWriter, r *http.Request, id string, status int) {
	var in input
	if !platform.Decode(w, r, &in) {
		return
	}
	item, err := s.save(r.Context(), platform.Actor(r.Context()), w.Header().Get("X-Request-ID"), id, in)
	if err != nil {
		Problem(w, r, err)
		return
	}
	platform.JSON(w, status, item)
}
func (s *Service) remove(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	revision, err := strconv.Atoi(r.Header.Get("If-Match"))
	if err != nil || revision < 1 {
		Problem(w, r, ErrInvalid)
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		Problem(w, r, err)
		return
	}
	defer tx.Rollback()
	item, err := scan(tx.QueryRowContext(ctx, "SELECT "+columns+" FROM registries WHERE id=?", chi.URLParam(r, "id")))
	if err != nil {
		Problem(w, r, err)
		return
	}
	if item.Revision != revision {
		Problem(w, r, ErrConflict)
		return
	}
	// The deployment foreign key restricts deletion when a saved revision references this registry.
	if _, err = tx.ExecContext(ctx, "DELETE FROM registries WHERE id=?", item.ID); err != nil {
		var failure interface{ Code() int }
		if errors.As(err, &failure) && failure.Code()&255 == 19 {
			err = ErrConflict
		}
		Problem(w, r, err)
		return
	}
	if item.secretID != "" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM secrets WHERE id=?", item.secretID); err != nil {
			Problem(w, r, err)
			return
		}
	}
	if err = platform.Audit(ctx, tx, platform.Actor(ctx), "registry.delete", item.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
		Problem(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		Problem(w, r, err)
		return
	}
	w.WriteHeader(204)
}
func (s *Service) test(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	item, err := s.Get(ctx, chi.URLParam(r, "id"))
	if err != nil {
		Problem(w, r, err)
		return
	}
	c, err := s.Credentials(ctx, item.ID, item.Host)
	if err == nil {
		err = s.prober.Probe(ctx, item.Host, c)
	}
	state := "succeeded"
	if err != nil {
		state = "failed"
	}
	if auditErr := platform.Audit(ctx, s.db, platform.Actor(ctx), "registry.test", item.ID, state, w.Header().Get("X-Request-ID"), time.Now()); auditErr != nil {
		Problem(w, r, auditErr)
		return
	}
	if err != nil {
		Problem(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]string{"status": "reachable"})
}
func Problem(w http.ResponseWriter, r *http.Request, err error) {
	status, code, msg := ErrorInfo(err)
	platform.Problem(w, r, status, code, msg)
}
func ErrorInfo(err error) (int, string, string) {
	switch {
	case errors.Is(err, ErrPlatform):
		return 422, "platform_mismatch", "This image does not support the Docker platform."
	case errors.Is(err, ErrInvalid):
		return 422, "invalid_registry", "Check the registry endpoint, name, and requested fields."
	case errors.Is(err, ErrMissing):
		return 404, "registry_not_found", "The registry or repository reference was not found."
	case errors.Is(err, ErrConflict):
		return 409, "registry_conflict", "The registry changed, already exists, or is referenced."
	case errors.Is(err, ErrDenied):
		return 403, "registry_denied", "The registry denied access."
	case errors.Is(err, ErrThrottled):
		return 429, "registry_throttled", "The registry is rate limiting requests."
	case errors.Is(err, platform.ErrKeyUnavailable):
		return 503, "key_unavailable", "The configured master key could not open the credentials."
	default:
		return 503, "registry_unavailable", "The registry or its saved configuration is unavailable."
	}
}

func (r Record) String() string { return fmt.Sprintf("registry %s revision %d", r.ID, r.Revision) }
