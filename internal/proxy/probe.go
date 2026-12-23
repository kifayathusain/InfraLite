package proxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"math"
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

type Certificate struct {
	Issuer   string    `json:"issuer"`
	Expiry   time.Time `json:"expiry"`
	Days     int       `json:"days"`
	Verified bool      `json:"verified"`
}

func (p *HTTPProbe) certificate(ctx context.Context, host string) (Certificate, bool) {
	origin := p.origins["https"]
	if origin == nil || !validDomain(host) {
		return Certificate{}, false
	}
	port := origin.Port()
	if port == "" {
		port = "443"
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: time.Second}, Config: &tls.Config{ServerName: host, RootCAs: p.roots, MinVersion: tls.VersionTLS12}}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(origin.Hostname(), port))
	var leaf *x509.Certificate
	if err != nil {
		var invalid x509.CertificateInvalidError
		if !errors.As(err, &invalid) || invalid.Reason != x509.Expired || invalid.Cert == nil || invalid.Cert.VerifyHostname(host) != nil {
			return Certificate{}, false
		}
		leaf = invalid.Cert
	} else {
		defer conn.Close()
		leaf = conn.(*tls.Conn).ConnectionState().PeerCertificates[0]
	}
	return Certificate{leaf.Issuer.CommonName, leaf.NotAfter, int(math.Floor(time.Until(leaf.NotAfter).Hours() / 24)), err == nil}, true
}
