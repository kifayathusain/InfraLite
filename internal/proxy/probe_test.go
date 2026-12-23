package proxy

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestExpiredCertificateAndUnavailableOrigin(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Fixture issuer"},
		DNSNames: []string{"expired.test"}, NotBefore: now.Add(-72 * time.Hour), NotAfter: now.Add(-36 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.NotFoundHandler())
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	probe, err := NewHTTPProbe("", server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	probe.roots = x509.NewCertPool()
	probe.roots.AddCert(server.Certificate())
	cert, ok := probe.certificate(t.Context(), "expired.test")
	if !ok || cert.Verified || cert.Days != -2 || cert.Issuer != "Fixture issuer" || !cert.Expiry.Equal(template.NotAfter) {
		t.Fatalf("unexpected certificate: %+v", cert)
	}
	if _, ok = probe.certificate(t.Context(), "another.test"); ok {
		t.Fatal("reported unrelated certificate")
	}
	server.Close()
	if _, ok = probe.certificate(t.Context(), "expired.test"); ok {
		t.Fatal("reported certificate for unavailable origin")
	}
}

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
	if c, ok := prober.certificate(t.Context(), "example.com"); !ok || !c.Verified || c.Expiry.IsZero() {
		t.Fatal(c)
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
