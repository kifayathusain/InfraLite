package proxy

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type PathRule struct {
	Prefix      string `json:"prefix"`
	Strip       bool   `json:"stripPrefix,omitempty"`
	ContainerID string `json:"containerId,omitempty"`
	Upstream    string `json:"upstream,omitempty"`
	Port        int    `json:"port,omitempty"`
	Redirect    string `json:"redirect,omitempty"`
	Dial        string `json:"dial,omitempty"`
}

var safePath = regexp.MustCompile(`^/[A-Za-z0-9_./~-]{0,240}$`)

func validatePath(p string) bool {
	if !safePath.MatchString(p) || strings.Contains(p, "//") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}
func redirectTarget(raw, current string) (string, string, bool) {
	if raw == "" {
		return "", "", false
	}
	if validatePath(raw) {
		return current, raw, true
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.RawPath != "" || !validDomain(u.Host) || u.Scheme != "http" && u.Scheme != "https" {
		return "", "", false
	}
	loc := u.Path
	if loc == "" {
		loc = "/"
	}
	return u.Host, loc, validatePath(loc)
}
func (s *Service) resolveDial(ctx context.Context, c current, id, upstream string, port int) (string, error) {
	if port < 1 || port > 65535 || port == 2019 || (id == "") == (upstream == "") {
		return "", ErrInvalid
	}
	if id != "" {
		if !hexID.MatchString(id) {
			return "", ErrInvalid
		}
		host, err := s.runtime.Upstream(ctx, c.target, id)
		if err != nil || host == "infralite" || !validDomain(host) {
			return "", ErrInvalid
		}
		return net.JoinHostPort(host, strconv.Itoa(port)), nil
	}
	if upstream == "infralite" || !(validDomain(upstream) || net.ParseIP(upstream) != nil) {
		return "", ErrInvalid
	}
	dial := net.JoinHostPort(upstream, strconv.Itoa(port))
	if !s.approved[dial] {
		return "", ErrInvalid
	}
	return dial, nil
}
func (s *Service) routeOptions(ctx context.Context, c current, r Route) (Route, error) {
	if len(r.Paths) > 20 || r.Compression != "" && !slices.Contains([]string{"gzip", "zstd", "both"}, r.Compression) || r.HeaderPolicy != "" && r.HeaderPolicy != "security" {
		return r, ErrInvalid
	}
	if r.ProbePath != "" && !validatePath(r.ProbePath) {
		return r, ErrInvalid
	}
	if r.Redirect != "" {
		if _, _, ok := redirectTarget(r.Redirect, r.Domain); !ok || r.ContainerID != "" || r.Upstream != "" || r.Port != 0 {
			return r, ErrInvalid
		}
	} else {
		dial, err := s.resolveDial(ctx, c, r.ContainerID, r.Upstream, r.Port)
		if err != nil {
			return r, err
		}
		r.Dial = dial
	}
	r.Paths = append([]PathRule(nil), r.Paths...)
	seen := map[string]bool{}
	for i, p := range r.Paths {
		if !validatePath(p.Prefix) || p.Prefix == "/" || strings.HasSuffix(p.Prefix, "/") || seen[p.Prefix] {
			return r, ErrInvalid
		}
		seen[p.Prefix] = true
		p.Dial = ""
		if p.Redirect != "" {
			if _, _, ok := redirectTarget(p.Redirect, r.Domain); !ok || p.ContainerID != "" || p.Upstream != "" || p.Port != 0 || p.Strip {
				return r, ErrInvalid
			}
		} else if p.ContainerID == "" && p.Upstream == "" && p.Port == 0 {
			if r.Dial == "" {
				return r, ErrInvalid
			}
			p.Dial = r.Dial
		} else {
			dial, err := s.resolveDial(ctx, c, p.ContainerID, p.Upstream, p.Port)
			if err != nil {
				return r, err
			}
			p.Dial = dial
		}
		r.Paths[i] = p
	}
	slices.SortFunc(r.Paths, func(a, b PathRule) int {
		if len(a.Prefix) > len(b.Prefix) {
			return -1
		}
		if len(a.Prefix) < len(b.Prefix) {
			return 1
		}
		return strings.Compare(a.Prefix, b.Prefix)
	})
	return r, nil
}
func routeRedirect(r Route, p string) string {
	for _, rule := range r.Paths {
		if p == rule.Prefix || strings.HasPrefix(p, rule.Prefix+"/") {
			return rule.Redirect
		}
	}
	return r.Redirect
}
func redirectCycle(all map[string]Route) bool {
	byHost := map[string]Route{}
	for _, r := range all {
		if r.Enabled {
			for _, h := range stringsOf(r) {
				byHost[h] = r
			}
		}
	}
	for host, r := range byHost {
		starts := []string{"/"}
		for _, p := range r.Paths {
			starts = append(starts, p.Prefix)
		}
		for _, initial := range starts {
			h, p := host, initial
			seen := map[string]bool{}
			for {
				key := h + ":" + p
				if seen[key] {
					return true
				}
				seen[key] = true
				r, ok := byHost[h]
				if !ok {
					break
				}
				next := routeRedirect(r, p)
				if next == "" {
					break
				}
				h, p, ok = redirectTarget(next, h)
				if !ok {
					break
				}
			}
		}
	}
	return false
}
func renderHandler(out *strings.Builder, depth string, dial, redirect string) {
	if redirect != "" {
		fmt.Fprintf(out, "%sredir * %s 308\n", depth, redirect)
		return
	}
	fmt.Fprintf(out, "%sreverse_proxy %s\n", depth, dial)
}
func renderOptions(out *strings.Builder, r Route) {
	if r.HeaderPolicy == "security" {
		out.WriteString("\theader {\n\t\tX-Content-Type-Options nosniff\n\t\tReferrer-Policy no-referrer\n\t}\n")
	}
	switch r.Compression {
	case "gzip", "zstd":
		fmt.Fprintf(out, "\tencode %s\n", r.Compression)
	case "both":
		out.WriteString("\tencode zstd gzip\n")
	}
	if len(r.Paths) == 0 {
		renderHandler(out, "\t", r.Dial, r.Redirect)
		return
	}
	for i, p := range r.Paths {
		fmt.Fprintf(out, "\t@infra%d path %s %s/*\n", i, p.Prefix, p.Prefix)
	}
	out.WriteString("\troute {\n")
	for i, p := range r.Paths {
		fmt.Fprintf(out, "\t\thandle @infra%d {\n", i)
		if p.Strip {
			fmt.Fprintf(out, "\t\t\turi strip_prefix %s\n", p.Prefix)
		}
		renderHandler(out, "\t\t\t", p.Dial, p.Redirect)
		out.WriteString("\t\t}\n")
	}
	out.WriteString("\t\thandle {\n")
	renderHandler(out, "\t\t\t", r.Dial, r.Redirect)
	out.WriteString("\t\t}\n\t}\n")
}
