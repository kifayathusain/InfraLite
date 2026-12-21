package proxy

import (
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestHTTPProbeVerifiesRouteTransportAndHost(t *testing.T) {
	fixture := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "example.com" || r.URL.Path != "/ready" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	httpServer := httptest.NewServer(fixture)
	defer httpServer.Close()
	httpsServer := httptest.NewTLSServer(fixture)
	defer httpsServer.Close()
	caFile := filepath.Join(t.TempDir(), "fixture-ca.pem")
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: httpsServer.Certificate().Raw})
	if err := os.WriteFile(caFile, cert, 0600); err != nil {
		t.Fatal(err)
	}
	prober, err := NewHTTPProbe(httpServer.URL, httpsServer.URL, caFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode string
		want bool
	}{{"http", false}, {"auto", true}, {"internal", true}} {
		got, err := prober.Probe(t.Context(), "example.com", "/ready", "", tc.mode)
		if err != nil || got != tc.want {
			t.Errorf("%s probe verified = %v, error %v", tc.mode, got, err)
		}
	}
	httpOnly, err := NewHTTPProbe(httpServer.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = httpOnly.Probe(t.Context(), "example.com", "/ready", "", "auto"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("missing HTTPS listener should fail the HTTPS probe", err)
	}
}
