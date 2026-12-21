package proxy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Route struct {
	Owner        string     `json:"owner,omitempty"`
	Paths        []PathRule `json:"paths,omitempty"`
	Redirect     string     `json:"redirect,omitempty"`
	Compression  string     `json:"compression,omitempty"`
	HeaderPolicy string     `json:"headerPolicy,omitempty"`
	ProbePath    string     `json:"probePath,omitempty"`
	ID           string     `json:"id,omitempty"`
	Domain       string     `json:"domain"`
	Aliases      []string   `json:"aliases,omitempty"`
	ContainerID  string     `json:"containerId,omitempty"`
	Upstream     string     `json:"upstream,omitempty"`
	Port         int        `json:"port,omitempty"`
	Enabled      bool       `json:"enabled"`
	TLS          string     `json:"tls,omitempty"`
	Dial         string     `json:"-"`
}
type Proposal struct {
	Action   string `json:"action"`
	Route    Route  `json:"route"`
	Existing string `json:"existing,omitempty"`
}
type FileChange struct {
	Before string `json:"before,omitempty"`
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
	Source string `json:"source,omitempty"`
}
type Preview struct {
	Route        Route        `json:"route"`
	Changes      []FileChange `json:"changes"`
	Confirmation string       `json:"confirmation"`
}
type plan struct {
	current       current
	after         map[string][]byte
	edits         []FileChange
	route         Route
	confirmedHost string
}

var (
	domainLabel = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	hexID       = regexp.MustCompile(`^[a-f0-9]{64}$`)
	routeID     = regexp.MustCompile(`^[a-f0-9]{24}$`)
)

const managedPrefix = "sites-enabled/infralite-"
const metadataPrefix = "# infralite-route "

func (s *Service) Editor(protected, approved []string) {
	s.key = platform.RandomToken()
	s.protected = map[string]bool{}
	for _, host := range protected {
		if trimmed := strings.TrimSpace(strings.ToLower(host)); trimmed != "" {
			s.protected[trimmed] = true
		}
	}
	s.approved = map[string]bool{}
	for _, value := range approved {
		value = strings.TrimSpace(value)
		host, port, err := net.SplitHostPort(value)
		n, parseErr := strconv.Atoi(port)
		if err == nil && parseErr == nil && n > 0 && n <= 65535 && (validDomain(host) || net.ParseIP(host) != nil) && n != 2019 {
			s.approved[net.JoinHostPort(host, port)] = true
		}
	}
}
func validDomain(host string) bool {
	if len(host) > 253 || net.ParseIP(host) != nil || !strings.Contains(host, ".") && host == "localhost" {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !domainLabel.MatchString(label) {
			return false
		}
	}
	return host != ""
}
func domainFrom(address string) string {
	address = strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(address), "http://"), "https://")
	if host, _, err := net.SplitHostPort(address); err == nil {
		return strings.Trim(host, "[]")
	}
	return address
}
func overlaps(a, b string) bool {
	return a == b || strings.HasPrefix(a, "*.") && strings.HasSuffix(b, a[1:]) || strings.HasPrefix(b, "*.") && strings.HasSuffix(a, b[1:])
}
func routePath(id string) string { return managedPrefix + id + ".caddy" }
func stringsOf(r Route) []string { return append([]string{r.Domain}, r.Aliases...) }
func (s *Service) protectedRoute(r Route) bool {
	for _, h := range stringsOf(r) {
		for p := range s.protected {
			if overlaps(h, p) {
				return true
			}
		}
	}
	return false
}
func render(r Route) []byte {
	var out strings.Builder
	meta, _ := json.Marshal(struct {
		Route
		Dial string `json:"dial"`
	}{r, r.Dial})
	out.WriteString(metadataPrefix)
	out.Write(meta)
	out.WriteByte('\n')
	if !r.Enabled {
		return []byte(out.String())
	}
	addresses := stringsOf(r)
	for i, host := range addresses {
		if r.TLS == "http" {
			addresses[i] = "http://" + host
		}
	}
	fmt.Fprintf(&out, "%s {\n", strings.Join(addresses, ", "))
	if r.TLS == "internal" {
		out.WriteString("\ttls internal\n")
	}
	renderOptions(&out, r)
	out.WriteString("}\n")
	return []byte(out.String())
}
func managed(files map[string][]byte) (map[string]Route, error) {
	routes := map[string]Route{}
	for name, raw := range files {
		if !strings.HasPrefix(name, managedPrefix) {
			continue
		}
		first, _, _ := bytes.Cut(raw, []byte{'\n'})
		encoded, ok := strings.CutPrefix(string(first), metadataPrefix)
		var item struct {
			Route
			Dial string `json:"dial"`
		}
		if !ok || json.Unmarshal([]byte(encoded), &item) != nil || !routeID.MatchString(item.ID) || routePath(item.ID) != name {
			return nil, ErrUnsafe
		}
		item.Route.Dial = item.Dial
		if !bytes.Equal(raw, render(item.Route)) {
			return nil, ErrDrift
		}
		routes[item.ID] = item.Route
	}
	return routes, nil
}
func (s *Service) normalize(ctx context.Context, c current, r Route) (Route, error) {
	r.Dial = ""
	if !validDomain(r.Domain) || len(r.Aliases) > 20 || s.protectedRoute(r) {
		return r, ErrInvalid
	}
	seen := map[string]bool{}
	for _, host := range stringsOf(r) {
		if !validDomain(host) || seen[host] {
			return r, ErrInvalid
		}
		seen[host] = true
	}
	if r.TLS == "" {
		r.TLS = "auto"
	}
	if !slices.Contains([]string{"auto", "internal", "http"}, r.TLS) {
		return r, ErrInvalid
	}
	return s.routeOptions(ctx, c, r)
}
func cloneFiles(src map[string][]byte) map[string][]byte {
	dst := make(map[string][]byte, len(src))
	for name, data := range src {
		dst[name] = data
	}
	return dst
}
func (s *Service) prepare(ctx context.Context, in Proposal) (plan, error) {
	return s.prepareFor(ctx, in, "")
}

func (s *Service) prepareFor(ctx context.Context, in Proposal, owner string) (plan, error) {
	c := s.inspect(ctx)
	if c.view.ReadOnly {
		return plan{}, ErrUnsafe
	}
	existing, err := managed(c.files.files)
	if err != nil {
		return plan{}, err
	}
	after := cloneFiles(c.files.files)
	p := plan{current: c, after: after}
	route := in.Route
	var extracted *block
	old, hasOld := existing[route.ID]
	if hasOld && old.Owner != owner || route.Owner != "" && route.Owner != owner {
		return p, ErrUnsafe
	}
	route.Owner = owner
	switch in.Action {
	case "delete":
		if !hasOld || s.protectedRoute(old) {
			return p, ErrUnsafe
		}
		delete(after, routePath(old.ID))
		p.route = old
		name := routePath(old.ID)
		p.edits = []FileChange{{Path: name, Kind: "delete", Detail: "Remove this managed site and release its hostname.", Before: string(c.files.files[name])}}
		return p, nil
	case "save":
		if route.ID != "" && !hasOld {
			return p, ErrInvalid
		}
	case "extract":
		if route.ID != "" || in.Existing == "" {
			return p, ErrInvalid
		}
		for _, b := range c.files.blocks {
			if strings.HasPrefix(b.source, managedPrefix) {
				continue
			}
			for _, a := range b.addresses {
				if a == in.Existing {
					if extracted != nil {
						return p, ErrUnsafe
					}
					copy := b
					extracted = &copy
				}
			}
		}
		if extracted == nil {
			return p, ErrUnsafe
		}
		dial, ok := simpleProxy(*extracted)
		if !ok {
			return p, ErrUnsafe
		}
		host, port, err := net.SplitHostPort(dial)
		if err != nil {
			return p, ErrUnsafe
		}
		parsed, err := strconv.Atoi(port)
		if err != nil {
			return p, ErrUnsafe
		}
		mode := "auto"
		if strings.HasPrefix(extracted.addresses[0], "http://") {
			mode = "http"
		}
		var names []string
		for _, a := range extracted.addresses {
			name := domainFrom(a)
			if !validDomain(name) || mode == "http" && !strings.HasPrefix(a, "http://") || mode != "http" && strings.HasPrefix(a, "http://") || a != name && a != "http://"+name && a != "https://"+name {
				return p, ErrUnsafe
			}
			names = append(names, name)
		}
		route = Route{Domain: names[0], Aliases: names[1:], Upstream: host, Port: parsed, Enabled: true, TLS: mode}
	default:
		return p, ErrInvalid
	}
	route, err = s.normalize(ctx, c, route)
	if err != nil {
		return p, err
	}
	if route.ID == "" {
		h := sha256.Sum256([]byte(route.Domain))
		route.ID = hex.EncodeToString(h[:12])
		if _, ok := existing[route.ID]; ok {
			return p, ErrDrift
		}
	}
	own := map[string]bool{}
	if hasOld {
		for _, host := range stringsOf(old) {
			own[host] = true
		}
	}
	if extracted != nil {
		for _, a := range extracted.addresses {
			own[domainFrom(a)] = true
		}
	}
	for id, item := range existing {
		if id == route.ID {
			continue
		}
		for _, a := range stringsOf(route) {
			for _, b := range stringsOf(item) {
				if overlaps(a, b) {
					return p, ErrDrift
				}
			}
		}
	}
	for _, b := range c.files.blocks {
		if b.snippet || b.source == routePath(route.ID) || extracted != nil && b.source == extracted.source && b.start == extracted.start {
			continue
		}
		for _, addr := range b.addresses {
			h := domainFrom(addr)
			for _, host := range stringsOf(route) {
				if overlaps(h, host) {
					return p, ErrDrift
				}
			}
		}
	}
	for _, other := range c.view.AdaptedHosts {
		if own[other] {
			continue
		}
		for _, host := range stringsOf(route) {
			if overlaps(host, other) {
				return p, ErrDrift
			}
		}
	}
	if extracted != nil {
		file := after[extracted.source]
		out := append([]byte(nil), file[:extracted.start]...)
		for _, line := range bytes.Split(file[extracted.start:extracted.end], []byte{'\n'}) {
			if mark := bytes.IndexByte(line, '#'); mark >= 0 {
				out = append(out, line[mark:]...)
				out = append(out, '\n')
			}
		}
		out = append(out, file[extracted.end:]...)
		after[extracted.source] = out
		p.edits = append(p.edits, FileChange{Path: extracted.source, Kind: "extract", Detail: "Move the selected standalone reverse proxy block. Other source bytes remain in place."})
	}
	if !c.files.topImport {
		for _, pattern := range c.files.imports {
			if pattern == "sites-enabled/*.caddy" {
				return p, ErrUnsafe
			}
		}
		raw := append([]byte(nil), after[c.files.root]...)
		if len(raw) > 0 && raw[len(raw)-1] != '\n' {
			raw = append(raw, '\n')
		}
		after[c.files.root] = append(raw, []byte("\nimport sites-enabled/*.caddy\n")...)
		p.edits = append(p.edits, FileChange{Path: c.files.root, Kind: "import", Detail: "Append a single sites-enabled/*.caddy import."})
	}
	existing[route.ID] = route
	if redirectCycle(existing) {
		return p, ErrInvalid
	}
	name := routePath(route.ID)
	after[name] = render(route)
	_, body, _ := bytes.Cut(after[name], []byte{'\n'})
	kind := "create"
	before := ""
	if hasOld {
		kind = "edit"
		_, previous, _ := bytes.Cut(c.files.files[name], []byte{10})
		before = string(previous)
	}
	p.edits = append(p.edits, FileChange{Path: name, Kind: kind, Detail: "Render this managed site.", Source: string(body), Before: before})
	sort.Slice(p.edits, func(i, j int) bool { return p.edits[i].Path < p.edits[j].Path })
	p.route = route
	if route.Enabled {
		p.confirmedHost = route.Domain
	}
	return p, nil
}
func (s *Service) signature(expiry string, p plan, actor string) string {
	h := hmac.New(sha256.New, []byte(s.key))
	raw, _ := json.Marshal([]string{expiry, actor, p.current.target.ID, p.current.target.Config, fingerprint(p.current.files.files), fingerprint(p.after)})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}
func (s *Service) confirm(p plan, actor string) string {
	expiry := strconv.FormatInt(time.Now().Add(3*time.Minute).Unix(), 10)
	return expiry + "." + s.signature(expiry, p, actor)
}
func (s *Service) preview(w http.ResponseWriter, r *http.Request) {
	var in Proposal
	if !platform.Decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	p, err := s.prepare(ctx, in)
	if err != nil {
		problem(w, r, err)
		return
	}
	platform.JSON(w, 200, Preview{Route: p.route, Changes: p.edits, Confirmation: s.confirm(p, platform.Actor(ctx))})
}
func (s *Service) managedRoutes(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	c := s.inspect(ctx)
	found, err := managed(c.files.files)
	if err != nil {
		problem(w, r, err)
		return
	}
	items := make([]Route, 0, len(found))
	for _, item := range found {
		items = append(items, item)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Domain < items[j].Domain })
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": ""})
}
