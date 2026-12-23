package proxy

import (
	"context"
	"crypto/hmac"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type writerRuntime interface {
	Runtime
	Validate(context.Context, docker.CaddyTarget, string) error
	Reload(context.Context, docker.CaddyTarget, string) error
}
type mutations struct {
	db        *sql.DB
	jobs      *platform.Jobs
	dir       string
	writer    writerRuntime
	prober    Prober
	mu        sync.Mutex
	writeFile func(string, change, bool) error
}

func (s *Service) Mutations(db *sql.DB, jobs *platform.Jobs, dataDir string, prober Prober) {
	writer, _ := s.runtime.(writerRuntime)
	s.mutate = &mutations{db: db, jobs: jobs, dir: filepath.Join(dataDir, "proxy-revisions"), writer: writer, prober: prober, writeFile: applyFile}
}

type applyInput struct {
	Proposal
	Confirmation string `json:"confirmation"`
}
type revision struct {
	ID           string            `json:"id"`
	State        string            `json:"state"`
	Message      string            `json:"message"`
	Before       string            `json:"beforeHash"`
	After        string            `json:"afterHash"`
	At           time.Time         `json:"createdAt"`
	Certificates map[string]string `json:"certificates"`
}
type journal struct {
	ActiveBefore, ActiveAfter []byte
	Target                    docker.CaddyTarget
	HostRoot                  string
	Root                      string
	Before, After             map[string][]byte
	Changes                   []change
	Route                     Route
	Old                       []Route
}

func (s *Service) registerApply(r chi.Router) {
	r.Post("/proxy/apply", s.apply)
	r.Get("/proxy/revisions", s.revisions)
	r.Post("/proxy/revisions/{id}/restore", s.restore)
}
func (s *Service) canWrite() bool {
	return s.mutate != nil && s.mutate.writer != nil && s.mutate.prober != nil
}
func (s *Service) confirmationOK(p plan, actor, token string) bool {
	expiry, mac, ok := strings.Cut(token, ".")
	sec, err := strconv.ParseInt(expiry, 10, 64)
	return ok && err == nil && len(mac) == 64 && time.Now().Unix() < sec && hmac.Equal([]byte(mac), []byte(s.signature(expiry, p, actor)))
}
func (s *Service) apply(w http.ResponseWriter, r *http.Request) {
	if !s.canWrite() {
		problem(w, r, ErrUnavailable)
		return
	}
	var input applyInput
	if !platform.Decode(w, r, &input) {
		return
	}
	if len(input.Confirmation) > 128 {
		problem(w, r, ErrInvalid)
		return
	}
	platform.Queue(w, r, s.mutate.jobs, "proxy.apply", "caddy", input)
}
func (s *Service) restore(w http.ResponseWriter, r *http.Request) {
	if !s.canWrite() {
		problem(w, r, ErrUnavailable)
		return
	}
	var input struct {
		Confirm bool `json:"confirm"`
	}
	if !platform.Decode(w, r, &input) {
		return
	}
	id := chi.URLParam(r, "id")
	if !input.Confirm || !hexID.MatchString(id) {
		problem(w, r, ErrInvalid)
		return
	}
	platform.Queue(w, r, s.mutate.jobs, "proxy.restore", "caddy", map[string]string{"revision": id})
}
func (s *Service) revisions(w http.ResponseWriter, r *http.Request) {
	cap := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 200 {
			problem(w, r, ErrInvalid)
			return
		}
		cap = n
	}
	after := r.URL.Query().Get("cursor")
	if after != "" && !hexID.MatchString(after) {
		problem(w, r, ErrInvalid)
		return
	}
	rows, err := s.mutate.db.QueryContext(r.Context(), "SELECT id,state,message,before_hash,after_hash,created_at,certificates FROM proxy_revisions WHERE (?='' OR rowid<(SELECT rowid FROM proxy_revisions WHERE id=?)) ORDER BY rowid DESC LIMIT ?", after, after, cap+1)
	if err != nil {
		problem(w, r, err)
		return
	}
	defer rows.Close()
	items := []revision{}
	for rows.Next() {
		var item revision
		var at int64
		var metadata string
		if err = rows.Scan(&item.ID, &item.State, &item.Message, &item.Before, &item.After, &at, &metadata); err != nil {
			problem(w, r, err)
			return
		}
		item.At = time.Unix(at, 0).UTC()
		if err = json.Unmarshal([]byte(metadata), &item.Certificates); err != nil {
			problem(w, r, err)
			return
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		problem(w, r, err)
		return
	}
	next := ""
	if len(items) > cap {
		items = items[:cap]
		next = items[cap-1].ID
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}
func (s *Service) Execute(ctx context.Context, job platform.Job) platform.JobResult {
	if !s.canWrite() {
		return outcome("failed", "Caddy writes require a checked runtime and a local probe origin.")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	s.mutate.mu.Lock()
	defer s.mutate.mu.Unlock()
	switch job.Operation {
	case "proxy.apply":
		var input applyInput
		if json.Unmarshal(job.Payload, &input) != nil {
			return outcome("failed", "Invalid proxy operation.")
		}
		p, err := s.prepare(ctx, input.Proposal)
		if err != nil || !s.confirmationOK(p, job.Actor, input.Confirmation) {
			return outcome("failed", "Caddy or its target changed. Create a fresh preview before applying.")
		}
		return s.commit(ctx, p, job.ID, job.Actor)
	case "proxy.restore":
		var input struct{ Revision string }
		if json.Unmarshal(job.Payload, &input) != nil || !hexID.MatchString(input.Revision) {
			return outcome("failed", "Invalid proxy revision.")
		}
		old, err := s.loadJournal(input.Revision)
		var state string
		if err != nil || s.mutate.db.QueryRowContext(ctx, "SELECT state FROM proxy_revisions WHERE id=?", input.Revision).Scan(&state) != nil || state != "applied" {
			return outcome("failed", "The revision is unavailable for restore.")
		}
		c := s.inspect(ctx)
		if c.view.ReadOnly || !sameTarget(c.target, old) || !fileMapEqual(c.files.files, old.After) {
			return outcome("failed", "The current source differs from this revision. Restore was refused.")
		}
		if !s.protectionMatches(old.Before, old.After, c.files.root) || applicationRoutesChanged(old.Before, old.After) {
			return outcome("failed", "Restore would change a protected management route.")
		}
		return s.commit(ctx, plan{current: c, after: old.Before}, job.ID, job.Actor)
	default:
		return outcome("failed", "Unknown proxy job.")
	}
}
func outcome(state, msg string) platform.JobResult {
	return platform.JobResult{State: state, Message: msg}
}
func (s *Service) saveJournal(id string, j journal) error {
	if !hexID.MatchString(id) {
		return ErrInvalid
	}
	if err := os.MkdirAll(s.mutate.dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(s.mutate.dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return ErrUnsafe
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	return writeAtomic(s.mutate.dir, id+".json", raw, 0600)
}
func (s *Service) loadJournal(id string) (journal, error) {
	var j journal
	if !hexID.MatchString(id) {
		return j, ErrInvalid
	}
	name, err := beneath(s.mutate.dir, id+".json")
	if err != nil {
		return j, err
	}
	raw, err := readJournalFile(name)
	if err != nil {
		return j, err
	}
	if err = json.Unmarshal(raw, &j); err != nil {
		return j, err
	}
	j.Target.MountSource = j.HostRoot
	return j, nil
}
func sameTarget(t docker.CaddyTarget, j journal) bool {
	return t.Explicit && !t.FileBind && !t.APIOnly && !t.AdminPublished && t.ID == j.Target.ID && t.Config == j.Target.Config && t.MountDestination == j.Target.MountDestination && t.MountSource == j.HostRoot
}
func (s *Service) commit(ctx context.Context, p plan, jobID, actor string) platform.JobResult {
	m := s.mutate
	if m.writer == nil || m.prober == nil {
		return outcome("failed", "Caddy validation or probing is unavailable.")
	}
	j := journal{Target: p.current.target, HostRoot: p.current.target.MountSource, Root: p.current.files.root, Before: p.current.files.files, After: p.after, Route: p.route}
	if _, ok := j.After[routePath(p.route.ID)]; !ok {
		j.Route = Route{}
	}
	j.Changes = fileChanges(j.Before, j.After)
	if len(j.Changes) == 0 {
		return outcome("succeeded", "Caddy configuration already matches the preview.")
	}
	if !s.protectionMatches(j.Before, j.After, j.Root) {
		return outcome("failed", "The change would affect a protected management route.")
	}
	for i, c := range j.Changes {
		if c.HadBefore {
			name, err := beneath(s.root, c.Name)
			if err != nil {
				return outcome("failed", "Could not verify the original files.")
			}
			info, err := os.Stat(name)
			if err != nil {
				return outcome("failed", "Could not verify original file permissions.")
			}
			j.Changes[i].Mode = uint32(info.Mode().Perm())
		}
	}
	old, _ := managed(j.Before)
	if current, ok := old[p.route.ID]; ok && current.Enabled {
		j.Old = []Route{current}
	}
	stage, err := stages(s.root, j.After)
	if err != nil {
		return outcome("failed", "Could not stage the full configuration.")
	}
	defer os.RemoveAll(stage)
	stageRoot := path.Join(j.Target.MountDestination, safeStageName(stage))
	main := path.Join(stageRoot, j.Root)
	for name, data := range j.After {
		actual, err := m.writer.Read(ctx, j.Target, path.Join(stageRoot, name))
		if err != nil || string(actual) != string(data) {
			return outcome("failed", "Caddy cannot see the staged configuration through the shared directory.")
		}
	}
	if m.writer.Validate(ctx, j.Target, main) != nil {
		return outcome("failed", "The installed Caddy binary rejected the staged configuration.")
	}
	j.ActiveBefore = p.current.adapted
	j.ActiveAfter, err = m.writer.Adapt(ctx, j.Target, main)
	if err != nil {
		return outcome("failed", "Could not adapt the staged Caddy configuration.")
	}
	current := s.inspect(ctx)
	if current.view.ReadOnly || !sameTarget(current.target, j) || !fileMapEqual(current.files.files, j.Before) {
		return outcome("failed", "Caddy files or active configuration changed during validation.")
	}
	id := platform.RandomToken()
	if err = s.saveJournal(id, j); err != nil {
		return outcome("failed", "Could not protect the original configuration.")
	}
	if _, err = m.db.ExecContext(ctx, "INSERT INTO proxy_revisions(id,job_id,actor,before_hash,after_hash,state,created_at) VALUES(?,?,?,?,?,'writing',?)", id, jobID, actor, fingerprint(j.Before), fingerprint(j.After), time.Now().Unix()); err != nil {
		return outcome("failed", "Could not record the Caddy recovery journal.")
	}
	apply := func() (map[string]string, error) {
		liveTarget, err := m.writer.Inspect(ctx)
		if err != nil || !sameTarget(liveTarget, j) {
			return nil, ErrDrift
		}
		for _, item := range j.Changes {
			if err = m.writeFile(s.root, item, false); err != nil {
				return nil, err
			}
		}
		final, err := collect(s.root, j.Root)
		if err != nil || !fileMapEqual(final.files, j.After) {
			return nil, ErrDrift
		}
		if err = m.writer.Validate(ctx, liveTarget, j.Target.Config); err != nil {
			return nil, err
		}
		// A concurrent API-only change also invalidates the plan.
		live, err := m.writer.Live(ctx, liveTarget)
		if err != nil || !sameJSON(live, p.current.adapted) {
			return nil, ErrDrift
		}
		if err = s.reload(ctx, j); err != nil {
			return nil, err
		}
		return s.probeRoutes(ctx, j.After, j.Route)
	}
	certificates, err := apply()
	if err != nil {
		recovery, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		if s.restoreFiles(recovery, j) != nil {
			s.record(recovery, id, "needs_review", "Caddy apply failed. Automatic recovery could not be verified.", nil)
			return outcome("needs_review", "Caddy apply failed. Protected originals are saved. Review the current configuration before retrying.")
		}
		s.record(recovery, id, "rolled_back", "Apply failed. The previous files and running configuration were restored.", nil)
		return outcome("failed", "Caddy apply failed. The previous files and running configuration were restored.")
	}
	if !s.record(ctx, id, "applied", "Caddy configuration validated, reloaded and checked.", certificates) {
		return outcome("needs_review", "Caddy reloaded. The recovery journal could not be finalized.")
	}
	return outcome("succeeded", "Caddy configuration validated, reloaded and checked.")
}
func (s *Service) reload(ctx context.Context, j journal) error {
	t, err := s.mutate.writer.Inspect(ctx)
	if err != nil || !sameTarget(t, j) {
		return ErrDrift
	}
	expected, err := s.mutate.writer.Adapt(ctx, t, t.Config)
	if err != nil {
		return err
	}
	if err = s.mutate.writer.Reload(ctx, t, t.Config); err != nil {
		return err
	}
	actual, err := s.mutate.writer.Live(ctx, t)
	if err != nil || !sameJSON(expected, actual) {
		return ErrDrift
	}
	return nil
}
func (s *Service) probeRoutes(ctx context.Context, files map[string][]byte, route Route) (map[string]string, error) {
	result := map[string]string{}
	routes := []Route{}
	if route.ID != "" {
		if route.Enabled {
			routes = append(routes, route)
		}
	} else {
		active, err := managed(files)
		if err != nil {
			return nil, err
		}
		for _, item := range active {
			if item.Enabled {
				routes = append(routes, item)
			}
		}
	}
	for _, r := range routes {
		p := r.ProbePath
		if p == "" {
			p = "/"
		}
		for _, host := range stringsOf(r) {
			ok, err := s.mutate.prober.Probe(ctx, host, p, routeRedirect(r, p), r.TLS)
			if s.mutate.db != nil && ctx.Err() == nil {
				if issueErr := platform.ObserveIssue(ctx, s.mutate.db, time.Now(), "Caddy probe", host, "Route verification failed", err != nil); issueErr != nil {
					slog.Warn("probe issue unavailable")
				}
			}
			if err != nil {
				return nil, err
			}
			result[host] = "unknown"
			if ok {
				result[host] = "verified"
			}
		}
	}
	return result, nil
}
func (s *Service) record(ctx context.Context, id, state, message string, certs map[string]string) bool {
	if certs == nil {
		certs = map[string]string{}
	}
	data, _ := json.Marshal(certs)
	_, err := s.mutate.db.ExecContext(ctx, "UPDATE proxy_revisions SET state=?,message=?,certificates=? WHERE id=?", state, message, data, id)
	return err == nil
}
func (s *Service) restoreFiles(ctx context.Context, j journal) error {
	t, err := s.mutate.writer.Inspect(ctx)
	if err != nil || !sameTarget(t, j) {
		return ErrDrift
	}
	active, activeErr := s.mutate.writer.Live(ctx, t)
	allowedActive := activeErr == nil && (sameJSON(active, j.ActiveBefore) || sameJSON(active, j.ActiveAfter))
	observed, err := collect(s.root, j.Root)
	if err != nil {
		return err
	}
	for name := range observed.files {
		if _, before := j.Before[name]; !before {
			if _, after := j.After[name]; !after {
				return ErrDrift
			}
		}
	}
	changed := map[string]bool{}
	for _, item := range j.Changes {
		changed[item.Name] = true
		if !stateMatches(s.root, item.Name, item.Before, item.HadBefore) && !stateMatches(s.root, item.Name, item.After, item.HasAfter) {
			return ErrDrift
		}
	}
	for name, data := range j.Before {
		if !changed[name] && !stateMatches(s.root, name, data, true) {
			return ErrDrift
		}
	}
	for i := len(j.Changes) - 1; i >= 0; i-- {
		if err = s.mutate.writeFile(s.root, j.Changes[i], true); err != nil {
			return err
		}
	}
	verified, err := collect(s.root, j.Root)
	if err != nil || !fileMapEqual(verified.files, j.Before) {
		return ErrDrift
	}
	if err = s.mutate.writer.Validate(ctx, t, t.Config); err != nil {
		return err
	}
	want, err := s.mutate.writer.Adapt(ctx, t, t.Config)
	if err != nil {
		return err
	}
	actual, err := s.mutate.writer.Live(ctx, t)
	if err != nil || !sameJSON(want, actual) {
		if !allowedActive {
			return ErrDrift
		}
		if err = s.reload(ctx, j); err != nil {
			return err
		}
	}
	for _, r := range j.Old {
		if _, err = s.probeRoutes(ctx, j.Before, r); err != nil {
			return err
		}
	}
	return nil
}
func (s *Service) Recover(ctx context.Context) error {
	if s.mutate == nil {
		return nil
	}
	rows, err := s.mutate.db.QueryContext(ctx, "SELECT id FROM proxy_revisions WHERE state='writing' ORDER BY rowid")
	if err != nil {
		return err
	}
	var pending []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range pending {
		j, err := s.loadJournal(id)
		if err == nil && s.canWrite() {
			err = s.restoreFiles(ctx, j)
		} else if err == nil {
			err = ErrUnavailable
		}
		if err != nil {
			if !s.record(ctx, id, "needs_review", "Interrupted Caddy change requires review. Protected originals were retained.", nil) {
				return errors.Join(err, ErrUnavailable)
			}
		} else if !s.record(ctx, id, "rolled_back", "Interrupted Caddy change was restored from its recovery journal.", nil) {
			return ErrUnavailable
		}
	}
	return nil
}
func (s *Service) protectionMatches(before, after map[string][]byte, rootFile string) bool {
	for name, old := range before {
		next := after[name]
		if string(old) == string(next) {
			continue
		}
		// Removing or changing the manager's own site is never a managed edit.
		blocks, err := parse(old, name)
		if err != nil {
			return false
		}
		nextBlocks, err := parse(next, name)
		if err != nil && len(next) > 0 {
			return false
		}
		for _, entry := range blocks {
			if entry.block == nil {
				continue
			}
			for _, addr := range entry.block.addresses {
				if !s.protectedRoute(Route{Domain: domainFrom(addr)}) {
					continue
				}
				unchanged := false
				for _, n := range nextBlocks {
					if n.block != nil && string(old[entry.block.start:entry.block.end]) == string(next[n.block.start:n.block.end]) {
						unchanged = true
						break
					}
				}
				if !unchanged {
					return false
				}
			}
		}
	}
	return rootFile != ""
}

func (s *Service) Observe(ctx context.Context, jobID string) string {
	if s.mutate == nil {
		return ""
	}
	var message string
	if s.mutate.db.QueryRowContext(ctx, "SELECT message FROM proxy_revisions WHERE job_id=?", jobID).Scan(&message) != nil {
		return "No Caddy file writes were recorded."
	}
	return message
}

func applicationRoutesChanged(before, after map[string][]byte) bool {
	for _, files := range []map[string][]byte{before, after} {
		managedRoutes, err := managed(files)
		if err != nil {
			return true
		}
		for _, item := range managedRoutes {
			if item.Owner != "" && string(before[routePath(item.ID)]) != string(after[routePath(item.ID)]) {
				return true
			}
		}
	}
	return false
}
