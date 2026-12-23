package applications

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Variable struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	SecretID string `json:"secretId,omitempty"`
}
type Storage struct {
	Type     string `json:"type"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}
type SecretView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var volumeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{1,95}$`)

func (s *Service) ConfigureStorage(secrets platform.Secrets, roots []string) error {
	s.secrets = secrets
	for _, root := range roots {
		if root == "" {
			continue
		}
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil || !filepath.IsAbs(canonical) || reserved(canonical) {
			return errInvalid
		}
		info, err := os.Stat(canonical)
		if err != nil || !info.IsDir() {
			return errInvalid
		}
		s.roots = append(s.roots, canonical)
	}
	return nil
}
func reserved(p string) bool {
	p = filepath.ToSlash(p)
	for _, blocked := range []string{"/", "/proc", "/sys", "/dev", "/run", "/var/run", "/etc", "/root", "/var/lib/docker", "/var/lib/containerd"} {
		if p == blocked || (blocked != "/" && strings.HasPrefix(p, blocked+"/")) {
			return true
		}
	}
	return false
}
func (s *Service) source(name string) (string, error) {
	if !filepath.IsAbs(name) || len(s.roots) == 0 {
		return "", errInvalid
	}
	canonical, err := filepath.EvalSymlinks(name)
	if err != nil || reserved(canonical) {
		return "", errInvalid
	}
	info, err := os.Stat(canonical)
	if err != nil || !(info.IsDir() || info.Mode().IsRegular()) {
		return "", errInvalid
	}
	for _, root := range s.roots {
		rel, err := filepath.Rel(root, canonical)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return canonical, nil
		}
	}
	return "", errInvalid
}
func (s *Service) workloadSettings(ctx context.Context, a App, c Config, reveal bool) ([]string, []docker.WorkloadMount, error) {
	if len(c.Variables) > 100 || len(c.Mounts) > 20 {
		return nil, nil, errInvalid
	}
	names := map[string]bool{}
	env := make([]string, 0, len(c.Variables))
	for _, v := range c.Variables {
		if !varName.MatchString(v.Name) || names[v.Name] || len(v.Value) > 4096 || strings.ContainsRune(v.Value, 0) || v.Value != "" && v.SecretID != "" {
			return nil, nil, errInvalid
		}
		names[v.Name] = true
		value := v.Value
		if v.SecretID != "" {
			var present int
			if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM app_secrets WHERE app_id=? AND secret_id=?", a.ID, v.SecretID).Scan(&present); err != nil {
				return nil, nil, err
			}
			if present != 1 {
				return nil, nil, errInvalid
			}
			if reveal {
				secret, err := s.secrets.Open(ctx, s.db, v.SecretID, "app/"+a.ID)
				if err != nil {
					return nil, nil, err
				}
				value = string(secret)
				clear(secret)
			}
		}
		if reveal {
			env = append(env, v.Name+"="+value)
		}
	}
	mounts := make([]docker.WorkloadMount, 0, len(c.Mounts))
	for _, m := range c.Mounts {
		if !strings.HasPrefix(m.Target, "/") || path.Clean(m.Target) != m.Target || reserved(m.Target) || strings.ContainsAny(m.Target, "\x00\\") || strings.HasSuffix(m.Target, ".sock") {
			return nil, nil, errInvalid
		}
		for _, existing := range mounts {
			if m.Target == existing.Target || strings.HasPrefix(m.Target, existing.Target+"/") || strings.HasPrefix(existing.Target, m.Target+"/") {
				return nil, nil, errInvalid
			}
		}
		source := m.Source
		switch m.Type {
		case "volume":
			if !volumeName.MatchString(source) {
				return nil, nil, errInvalid
			}
			item, err := s.engine.Volume(ctx, source)
			if err != nil {
				return nil, nil, err
			}
			if item.ID != source || item.Driver != "local" {
				return nil, nil, errInvalid
			}
		case "bind":
			if !m.ReadOnly {
				return nil, nil, errInvalid
			}
			var err error
			source, err = s.source(m.Source)
			if err != nil {
				return nil, nil, err
			}
		default:
			return nil, nil, errInvalid
		}
		mounts = append(mounts, docker.WorkloadMount{Type: m.Type, Source: source, Target: m.Target, ReadOnly: m.ReadOnly})
	}
	return env, mounts, nil
}
func (s *Service) writerAvailable(ctx context.Context, mounts []docker.WorkloadMount) error {
	var names []string
	for _, m := range mounts {
		if m.Type == "volume" && !m.ReadOnly {
			names = append(names, m.Source)
		}
	}
	if len(names) == 0 {
		return nil
	}
	containers, err := s.engine.Containers(ctx)
	if err != nil {
		return err
	}
	for _, c := range containers {
		if c.State != "running" && c.State != "restarting" && c.State != "paused" {
			continue
		}
		for _, m := range c.Mounts {
			if m.Type == "volume" && m.Writable && slices.Contains(names, m.Name) {
				return errConflict
			}
		}
	}
	return nil
}

type configInput struct {
	Revision int    `json:"expectedRevision"`
	Config   Config `json:"config"`
}

func configDiff(before, after Config) []string {
	changed := []string{}
	for _, field := range []struct {
		name     string
		old, new any
	}{
		{"Image and pull policy", before.imageRequest(), after.imageRequest()}, {"Network and ports", []any{before.NetworkID, before.Port, before.HostPort}, []any{after.NetworkID, after.Port, after.HostPort}},
		{"Resources and restart policy", []any{before.Memory, before.CPUs, before.Restart}, []any{after.Memory, after.CPUs, after.Restart}},
		{"Readiness", before.Health, after.Health}, {"Docker health check", before.DockerHealth, after.DockerHealth}, {"Domains", before.Domains, after.Domains}, {"Environment", before.Variables, after.Variables}, {"Storage", before.Mounts, after.Mounts},
	} {
		if !reflect.DeepEqual(field.old, field.new) {
			changed = append(changed, field.name)
		}
	}
	return changed
}
func (s *Service) prepareConfig(w http.ResponseWriter, r *http.Request, save bool) {
	var in configInput
	if !platform.Decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	app, err := s.app(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if app.Revision != in.Revision {
		problem(w, r, errConflict)
		return
	}
	defaults(&in.Config)
	if err = s.validate(ctx, in.Config); err != nil {
		problem(w, r, err)
		return
	}
	if _, _, err = s.workloadSettings(ctx, app, in.Config, false); err != nil {
		problem(w, r, err)
		return
	}
	changes := configDiff(app.Config, in.Config)
	if !save {
		platform.JSON(w, 200, map[string]any{"changes": changes, "requiresRecreation": app.Active != "" && len(changes) > 0, "downtime": app.Active != ""})
		return
	}
	if len(changes) == 0 {
		platform.JSON(w, 200, app)
		return
	}
	raw, _ := json.Marshal(in.Config)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback()
	var busy int
	if err = tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM jobs WHERE target=? AND state IN ('queued','running')", "app:"+app.ID).Scan(&busy); err != nil {
		problem(w, r, err)
		return
	}
	if busy != 0 {
		problem(w, r, errConflict)
		return
	}
	result, err := tx.ExecContext(ctx, "UPDATE apps SET config=?,registry_id=NULLIF(?,''),revision=revision+1 WHERE id=? AND revision=?", raw, in.Config.RegistryID, app.ID, in.Revision)
	if err != nil {
		problem(w, r, err)
		return
	}
	if count, _ := result.RowsAffected(); count != 1 {
		problem(w, r, errConflict)
		return
	}
	if err = platform.Audit(ctx, tx, platform.Actor(ctx), "app.configure", app.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
		problem(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		problem(w, r, err)
		return
	}
	app.Revision++
	app.Config = in.Config
	platform.JSON(w, 200, app)
}
func ParseEnv(data string) ([]Variable, error) {
	if len(data) > 24<<10 {
		return nil, errInvalid
	}
	output := []Variable{}
	found := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, foundEquals := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if !foundEquals || !varName.MatchString(key) || found[key] || strings.ContainsRune(value, 0) || len(value) > 4096 || len(output) >= 100 {
			return nil, errInvalid
		}
		if strings.HasPrefix(value, "'") || strings.HasPrefix(value, "\"") {
			if len(value) < 2 || value[0] != value[len(value)-1] {
				return nil, errInvalid
			}
			value = value[1 : len(value)-1]
		}
		found[key] = true
		output = append(output, Variable{Name: key, Value: value})
	}
	return output, scanner.Err()
}
func (s *Service) importEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Data string `json:"data"`
	}
	if !platform.Decode(w, r, &body) {
		return
	}
	items, err := ParseEnv(body.Data)
	if err != nil {
		problem(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	platform.JSON(w, 200, map[string]any{"items": items})
}
func (s *Service) listSecrets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if _, err := s.app(ctx, id); err != nil {
		problem(w, r, err)
		return
	}
	rows, err := s.db.QueryContext(ctx, "SELECT secret_id,name,created_at FROM app_secrets WHERE app_id=? ORDER BY rowid DESC LIMIT 200", id)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	items := []SecretView{}
	for rows.Next() {
		var v SecretView
		var t int64
		if err = rows.Scan(&v.ID, &v.Name, &t); err != nil {
			problem(w, r, err)
			return
		}
		v.CreatedAt = time.Unix(t, 0).UTC()
		items = append(items, v)
	}
	if err = rows.Err(); err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
}
func (s *Service) createSecret(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if !platform.Decode(w, r, &body) {
		return
	}
	if !varName.MatchString(body.Name) || body.Value == "" || len(body.Value) > 8192 || strings.ContainsRune(body.Value, 0) {
		problem(w, r, errInvalid)
		return
	}
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if _, err := s.app(ctx, id); err != nil {
		problem(w, r, err)
		return
	}
	if err := s.secrets.VerifyExisting(ctx, s.db); err != nil {
		problem(w, r, err)
		return
	}
	sealed, err := s.secrets.Seal("app/"+id, []byte(body.Value))
	if err != nil {
		problem(w, r, err)
		return
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer tx.Rollback()
	if err = sealed.Insert(ctx, tx); err != nil {
		problem(w, r, err)
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err = tx.ExecContext(ctx, "INSERT INTO app_secrets VALUES(?,?,?,?)", id, sealed.ID, body.Name, now.Unix()); err != nil {
		problem(w, r, err)
		return
	}
	if err = platform.Audit(ctx, tx, platform.Actor(ctx), "app.secret.create", id, "succeeded", w.Header().Get("X-Request-ID"), now); err != nil {
		problem(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 201, SecretView{ID: sealed.ID, Name: body.Name, CreatedAt: now})
}
func (s *Service) duplicate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Revision int    `json:"expectedRevision"`
	}
	if !platform.Decode(w, r, &in) {
		return
	}
	if !validName.MatchString(in.Name) {
		problem(w, r, errInvalid)
		return
	}
	ctx := r.Context()
	a, err := s.app(ctx, chi.URLParam(r, "id"))
	if err != nil {
		problem(w, r, err)
		return
	}
	if a.Revision != in.Revision {
		problem(w, r, errConflict)
		return
	}
	a.Config.Variables = slices.DeleteFunc(a.Config.Variables, func(v Variable) bool { return v.SecretID != "" })
	a.Config.Mounts = slices.DeleteFunc(a.Config.Mounts, func(m Storage) bool { return !m.ReadOnly })
	a.Config.HostPort = 0
	a.ID, a.Name, a.Active, a.Revision, a.CreatedAt = platform.RandomToken(), in.Name, "", 1, time.Now().UTC().Truncate(time.Second)
	raw, _ := json.Marshal(a.Config)
	if _, err = s.db.ExecContext(ctx, "INSERT INTO apps(id,name,revision,config,registry_id,created_at) VALUES(?,?,1,?,NULLIF(?,''),?)", a.ID, a.Name, raw, a.Config.RegistryID, a.CreatedAt.Unix()); err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 201, a)
}
func missing(err error) bool { return errors.Is(err, docker.ErrMissing) }
