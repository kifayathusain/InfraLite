package registry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type Distribution struct{ client *http.Client }

func NewDistribution(transport http.RoundTripper) *Distribution {
	return &Distribution{client: &http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}
func base(host string) string {
	if host == "docker.io" {
		return "https://registry-1.docker.io"
	}
	return "https://" + host
}
func (d *Distribution) Probe(ctx context.Context, host string, c Credential) error {
	rsp, err := d.request(ctx, host, "/v2/", "", c, "")
	if err != nil {
		return err
	}
	defer rsp.Body.Close()
	return status(rsp.StatusCode)
}
func status(code int) error {
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == 401 || code == 403:
		return ErrDenied
	case code == 404:
		return ErrMissing
	case code == 429:
		return ErrThrottled
	default:
		return ErrUnavailable
	}
}

var challengeField = regexp.MustCompile(`(?i)([a-z]+)="([^"\r\n]*)"`)

func tokenRealm(host, challenge string) (*url.URL, string, error) {
	scheme, params, _ := strings.Cut(challenge, " ")
	if !strings.EqualFold(scheme, "bearer") {
		return nil, "", ErrDenied
	}
	values := map[string]string{}
	for _, match := range challengeField.FindAllStringSubmatch(params, -1) {
		values[strings.ToLower(match[1])] = match[2]
	}
	u, err := url.Parse(values["realm"])
	if err != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Host == "" {
		return nil, "", ErrDenied
	}
	// Docker Hub's token issuer is distinct from its content endpoint.
	if host == "docker.io" {
		if u.Host != "auth.docker.io" || u.Path != "/token" {
			return nil, "", ErrDenied
		}
	} else if u.Host != host {
		return nil, "", ErrDenied
	}
	u.RawQuery = ""
	return u, values["service"], nil
}
func (d *Distribution) request(ctx context.Context, host, path, scope string, c Credential, accept string) (*http.Response, error) {
	makeRequest := func(token string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base(host)+path, nil)
		if err != nil {
			return nil, ErrInvalid
		}
		if accept != "" {
			req.Header.Set("Accept", accept)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		} else if c.Username != "" {
			req.SetBasicAuth(c.Username, c.Password)
		}
		resp, err := d.client.Do(req)
		if err != nil {
			return nil, ErrUnavailable
		}
		return resp, nil
	}
	resp, err := makeRequest("")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		return resp, err
	}
	challenge := resp.Header.Get("Www-Authenticate")
	resp.Body.Close()
	u, service, err := tokenRealm(host, challenge)
	if err != nil {
		return nil, err
	}
	q := url.Values{}
	if service != "" {
		q.Set("service", service)
	}
	if scope != "" {
		q.Set("scope", scope)
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, ErrInvalid
	}
	if c.Username != "" {
		req.SetBasicAuth(c.Username, c.Password)
	}
	tokenResp, err := d.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer tokenResp.Body.Close()
	if err = status(tokenResp.StatusCode); err != nil {
		return nil, err
	}
	var token struct {
		Token       string
		AccessToken string `json:"access_token"`
	}
	if json.NewDecoder(io.LimitReader(tokenResp.Body, 64<<10)).Decode(&token) != nil {
		return nil, ErrUnavailable
	}
	if token.Token == "" {
		token.Token = token.AccessToken
	}
	if len(token.Token) == 0 || strings.ContainsAny(token.Token, "\r\n") {
		return nil, ErrDenied
	}
	return makeRequest(token.Token)
}

type DemoProbe struct{}

func (DemoProbe) Probe(_ context.Context, _ string, c Credential) error {
	if c.Username == "denied" {
		return ErrDenied
	}
	return nil
}
