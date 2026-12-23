package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/docker"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Runtime interface {
	Inspect(context.Context) (docker.CaddyTarget, error)
	Version(context.Context, docker.CaddyTarget) (string, error)
	Read(context.Context, docker.CaddyTarget, string) ([]byte, error)
	Adapt(context.Context, docker.CaddyTarget, string) ([]byte, error)
	Live(context.Context, docker.CaddyTarget) ([]byte, error)
	Logs(context.Context, docker.CaddyTarget) ([]map[string]string, error)
	Upstream(context.Context, docker.CaddyTarget, string) (string, error)
}

type Service struct {
	mutate              *mutations
	runtime             Runtime
	root, hostRoot      string
	key                 string
	protected, approved map[string]bool
}

func New(runtime Runtime, root, hostRoot string) *Service {
	if root != "" {
		full, err := filepath.Abs(root)
		if err == nil {
			if real, err := filepath.EvalSymlinks(full); err == nil && filepath.Dir(real) != real {
				root = real
			} else {
				root = ""
			}
		} else {
			root = ""
		}
	}
	if hostRoot == "" {
		hostRoot = filepath.ToSlash(root)
	}
	return &Service{runtime: runtime, root: root, hostRoot: hostRoot}
}

type Observed struct {
	Upstream    string   `json:"upstream,omitempty"`
	Addresses   []string `json:"addresses"`
	Source      string   `json:"source,omitempty"`
	Extractable bool     `json:"extractable"`
}
type Inspection struct {
	Certificates    map[string]Certificate `json:"certificates,omitempty"`
	Authority       string                 `json:"authority"`
	LiveReadable    bool                   `json:"liveReadable"`
	ProbeConfigured bool                   `json:"probeConfigured"`
	ApplyConfigured bool                   `json:"applyConfigured"`
	Available       bool                   `json:"available"`
	ReadOnly        bool                   `json:"readOnly"`
	Version         string                 `json:"version,omitempty"`
	Target          *docker.CaddyTarget    `json:"target,omitempty"`
	Diagnostics     []string               `json:"diagnostics"`
	Imports         []string               `json:"imports"`
	Sources         map[string]string      `json:"sources"`
	Routes          []Observed             `json:"routes"`
	AdaptedHosts    []string               `json:"adaptedHosts"`
}
type current struct {
	target  docker.CaddyTarget
	files   snapshot
	view    Inspection
	adapted []byte
}

var addressView = regexp.MustCompile(`^([a-zA-Z0-9*_.:-]+|https?://[a-zA-Z0-9*_.:-]+)$`)
var directiveView = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,48}$`)

func redact(src []byte) string {
	tokens, err := lex(src)
	if err != nil {
		return "[unsupported source hidden]"
	}
	lines := strings.Split(string(src), "\n")
	for i := range lines {
		lines[i] = ""
	}
	lastLine := -1
	for _, item := range tokens {
		if item.line != lastLine {
			lastLine = item.line
			switch {
			case brace(item, "{") || brace(item, "}"):
				lines[item.line] = item.value
			case !item.quoted && directiveView.MatchString(item.value):
				switch item.value {
				case "import", "reverse_proxy", "respond", "header", "redir", "handle", "handle_path", "route", "encode", "tls", "log", "file_server", "root", "basicauth", "basic_auth", "request_header", "forward_auth", "php_fastcgi", "admin", "auto_https":
					lines[item.line] = item.value + " [arguments hidden]"
				default:
					lines[item.line] = "[line hidden]"
				}
			default:
				lines[item.line] = "[line hidden]"
			}
		}
	}
	return strings.Join(lines, "\n")
}
func viewRoutes(s snapshot) []Observed {
	routes := []Observed{}
	for _, b := range s.blocks {
		if b.snippet || len(b.addresses) == 0 {
			continue
		}
		r := Observed{Source: b.source, Addresses: []string{}}
		for _, a := range b.addresses {
			if addressView.MatchString(a) {
				r.Addresses = append(r.Addresses, a)
			}
		}
		r.Upstream, r.Extractable = simpleProxy(b)
		if len(r.Addresses) > 0 {
			routes = append(routes, r)
		}
	}
	return routes
}
func simpleProxy(b block) (string, bool) {
	if len(b.body) != 2 || b.body[0].value != "reverse_proxy" || b.body[0].quoted || b.body[0].line != b.body[1].line || b.body[1].quoted || !addressView.MatchString(b.body[1].value) {
		return "", false
	}
	return b.body[1].value, true
}
func hosts(raw []byte) []string {
	var doc struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct{ Routes []jsonRoute }
			}
		}
	}
	if json.Unmarshal(raw, &doc) != nil {
		return []string{}
	}
	names := map[string]bool{}
	var visit func([]jsonRoute)
	visit = func(routes []jsonRoute) {
		for _, r := range routes {
			for _, match := range r.Match {
				for _, host := range match.Host {
					if addressView.MatchString(host) {
						names[strings.ToLower(host)] = true
					}
				}
			}
			for _, h := range r.Handle {
				visit(h.Routes)
			}
		}
	}
	for _, srv := range doc.Apps.HTTP.Servers {
		visit(srv.Routes)
	}
	result := make([]string, 0, len(names))
	for h := range names {
		result = append(result, h)
	}
	sort.Strings(result)
	return result
}

type jsonRoute struct {
	Match  []struct{ Host []string }      `json:"match"`
	Handle []struct{ Routes []jsonRoute } `json:"handle"`
}

func (s *Service) inspect(ctx context.Context) current {
	c := current{view: Inspection{ReadOnly: true, Diagnostics: []string{}, Imports: []string{}, Sources: map[string]string{}, Routes: []Observed{}, AdaptedHosts: []string{}}}
	warn := func(message string) { c.view.Diagnostics = append(c.view.Diagnostics, message) }
	if s.runtime == nil {
		warn("Configure a local Caddy container and a shared configuration directory.")
		return c
	}
	t, err := s.target(ctx)
	if err != nil {
		warn("Caddy could not be identified. Set an explicit container name or ID.")
		return c
	}
	c.target = t
	c.view.Available = true
	c.view.Target = &t
	c.view.Authority = "Caddyfile"
	c.view.ProbeConfigured = s.mutate != nil && s.mutate.prober != nil
	if v, err := s.runtime.Version(ctx, t); err == nil {
		c.view.Version = v
	} else {
		warn("Could not verify the installed Caddy binary.")
	}
	if t.AdminPublished {
		warn("The admin listener is published or Caddy uses host networking. Changes require an isolated admin listener.")
	}
	if t.APIOnly {
		c.view.Authority = "Admin API (persistence unverified)"
		warn("Caddy has no confirmed Caddyfile startup source. The running configuration is read-only.")
		if data, err := s.runtime.Live(ctx, t); err == nil {
			c.view.LiveReadable = true
			c.view.AdaptedHosts = hosts(data)
		}
		return c
	}
	if raw, err := s.runtime.Read(ctx, t, t.Config); err == nil {
		c.view.Sources[path.Base(t.Config)] = redact(raw)
		if entries, e := parse(raw, path.Base(t.Config)); e == nil {
			var partial snapshot
			for _, entry := range entries {
				if entry.block != nil {
					partial.blocks = append(partial.blocks, *entry.block)
				}
			}
			c.view.Routes = viewRoutes(partial)
			for i := range c.view.Routes {
				c.view.Routes[i].Extractable = false
			}
		}
	}
	if raw, err := s.runtime.Adapt(ctx, t, t.Config); err == nil {
		c.adapted = raw
		c.view.AdaptedHosts = hosts(raw)
	} else {
		warn("The installed Caddy binary could not adapt the source.")
	}
	if t.FileBind {
		warn("Caddy uses a single-file bind. Mount the configuration directory in both services before editing.")
		return c
	}
	if t.MountDestination == "" || s.root == "" || t.MountSource != s.hostRoot {
		warn("The configuration directory mount could not be matched to the manager's local directory.")
		return c
	}
	rootFile := strings.TrimPrefix(t.Config, t.MountDestination+"/")
	files, err := collect(s.root, rootFile)
	if err != nil {
		warn("Imports or source syntax could not be safely inspected. The source is read-only.")
		return c
	}
	c.files = files
	c.view.Routes = viewRoutes(files)
	c.view.Imports = append(c.view.Imports, files.imports...)
	for name, raw := range files.files {
		c.view.Sources[name] = redact(raw)
	}
	for name, raw := range files.files {
		actual, err := s.runtime.Read(ctx, t, path.Join(t.MountDestination, name))
		if err != nil || string(actual) != string(raw) {
			warn("The manager and Caddy do not read the same configuration bytes.")
			return c
		}
	}
	if path.Dir(rootFile) != "." {
		warn("The Caddyfile must be at the root of the shared directory to write managed imports.")
		return c
	}
	if !t.Explicit {
		warn("Select this Caddy container explicitly to enable changes.")
	}
	if live, err := s.runtime.Live(ctx, t); err != nil || !sameJSON(live, c.adapted) {
		warn("The running admin configuration could not be matched to the adapted file.")
		return c
	}
	c.view.LiveReadable = true
	c.view.ReadOnly = !t.Explicit || t.AdminPublished || c.view.Version == ""
	c.view.ApplyConfigured = !c.view.ReadOnly && s.canWrite()
	return c
}
func (s *Service) Register(r chi.Router) {
	r.Get("/proxy/routes", s.routes)
	r.Get("/proxy/targets", s.targets)
	r.Post("/proxy/targets", s.selectTarget)
	r.Get("/proxy/logs", s.logs)
	r.Get("/proxy/managed", s.managedRoutes)
	r.Post("/proxy/preview", s.preview)
	if s.mutate != nil {
		s.registerApply(r)
	}
}
func (s *Service) routes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	platform.JSON(w, 200, s.withCertificates(ctx))
}
func (s *Service) withCertificates(ctx context.Context) Inspection {
	v := s.inspect(ctx).view
	if s.mutate != nil {
		if p, ok := s.mutate.prober.(*HTTPProbe); ok && p.origins["https"] != nil {
			v.Certificates = map[string]Certificate{}
			checks, stop := context.WithTimeout(ctx, 2*time.Second)
			defer stop()
			for i, h := range v.AdaptedHosts {
				if i >= 12 || checks.Err() != nil {
					break
				}
				if cert, ok := p.certificate(checks, h); ok {
					v.Certificates[h] = cert
				}
			}
		}
	}
	return v
}

func (s *Service) Monitor(ctx context.Context) {
	if s.mutate == nil || s.mutate.prober == nil {
		return
	}
	tick := time.NewTicker(5 * time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		check, stop := context.WithTimeout(ctx, 10*time.Second)
		v := s.withCertificates(check)
		for host, c := range v.Certificates {
			if err := platform.ObserveIssue(check, s.mutate.db, time.Now(), "Certificate", host, c.Expiry.UTC().Format("2006-01-02"), c.Days <= 14); err != nil {
				break
			}
		}
		stop()
	}
}
func (s *Service) logs(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	if s.runtime == nil {
		problem(w, r, ErrUnavailable)
		return
	}
	t, err := s.target(ctx)
	if err != nil {
		problem(w, r, err)
		return
	}
	items, err := s.runtime.Logs(ctx, t)
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
}
func problem(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		platform.Problem(w, r, 422, "invalid_route", "Check the route fields and its approved destination.")
	case errors.Is(err, ErrDrift):
		platform.Problem(w, r, 409, "proxy_drift", "Caddy configuration changed. Review a fresh preview.")
	case errors.Is(err, ErrUnsafe):
		platform.Problem(w, r, 409, "proxy_read_only", "The Caddy source or requested site cannot be edited safely.")
	default:
		platform.Problem(w, r, 503, "proxy_unavailable", "Caddy or its configuration integration is unavailable.")
	}
}
