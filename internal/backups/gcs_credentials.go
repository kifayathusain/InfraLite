package backups

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

func gcsClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func NewGCS(tokenFile string) *GCS {
	if tokenFile == "" {
		return nil
	}
	return newGCS(func() (string, error) {
		f, err := os.Open(tokenFile)
		if err != nil {
			return "", errors.New("GCS access token unavailable")
		}
		defer f.Close()
		b, err := io.ReadAll(io.LimitReader(f, 16385))
		if err != nil || len(b) > 16384 {
			return "", errors.New("GCS access token unavailable")
		}
		return strings.TrimSpace(string(b)), nil
	})
}

// The credential source may refresh tokens throughout the manager's lifetime.
func NewGCSWithADC(ctx context.Context) (*GCS, error) {
	ctx = context.WithValue(ctx, oauth2.HTTPClient, gcsClient(15*time.Second))
	creds, err := google.FindDefaultCredentials(ctx, "https://www.googleapis.com/auth/devstorage.read_write")
	if err != nil {
		return nil, errors.New("Google application default credentials unavailable")
	}
	source := oauth2.ReuseTokenSource(nil, creds.TokenSource)
	return newGCS(func() (string, error) {
		token, err := source.Token()
		if err != nil {
			return "", errors.New("Google access token unavailable")
		}
		return token.AccessToken, nil
	}), nil
}

func newGCS(token func() (string, error)) *GCS {
	return &GCS{base: "https://storage.googleapis.com", client: gcsClient(time.Minute), token: token}
}
