package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type Prober interface {
	Probe(ctx context.Context, host, path, redirect, tlsMode string) (bool, error)
}
type HTTPProbe struct {
	origins map[string]*url.URL
	roots   *x509.CertPool
}

func localOrigin(origin string) (*url.URL, error) {
	u, err := url.Parse(origin)
	if err != nil || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, ErrInvalid
	}
	ip := net.ParseIP(u.Hostname())
	if u.Hostname() != "localhost" && (ip == nil || !ip.IsPrivate() && !ip.IsLoopback()) {
		return nil, ErrInvalid
	}
	return u, nil
}

func NewHTTPProbe(origin, httpsOrigin, ca string) (*HTTPProbe, error) {
	origins := map[string]*url.URL{}
	if origin != "" {
		u, err := localOrigin(origin)
		if err != nil {
			return nil, err
		}
		origins[u.Scheme] = u
	}
	if httpsOrigin != "" {
		u, err := localOrigin(httpsOrigin)
		if err != nil || u.Scheme != "https" || origins["https"] != nil {
			return nil, ErrInvalid
		}
		origins["https"] = u
	}
	if len(origins) == 0 {
		return nil, ErrInvalid
	}
	var roots *x509.CertPool
	if ca != "" {
		pem, err := os.ReadFile(ca)
		if err != nil {
			return nil, ErrUnavailable
		}
		roots, _ = x509.SystemCertPool()
		if roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, ErrInvalid
		}
	}
	return &HTTPProbe{origins: origins, roots: roots}, nil
}
func (p *HTTPProbe) Probe(ctx context.Context, host, probePath, redirect, tlsMode string) (bool, error) {
	if !validDomain(host) || !validatePath(probePath) {
		return false, ErrInvalid
	}
	scheme := "https"
	if tlsMode == "http" {
		scheme = "http"
	}
	origin := p.origins[scheme]
	if origin == nil {
		return false, ErrUnavailable
	}
	target := *origin
	target.Path = probePath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return false, ErrInvalid
	}
	req.Host = host
	transport := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{ServerName: host, RootCAs: p.roots, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return false, ErrUnavailable
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if redirect != "" {
		location := strings.TrimSpace(response.Header.Get("Location"))
		if response.StatusCode != http.StatusPermanentRedirect || location != redirect {
			return false, ErrUnavailable
		}
	} else if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false, ErrUnavailable
	}
	return response.TLS != nil && len(response.TLS.VerifiedChains) > 0, nil
}
