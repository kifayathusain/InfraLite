package platform

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestShell(t *testing.T) {
	for _, tc := range []struct {
		path   string
		status int
		body   string
	}{
		{"/api/v1/health", 200, "\"status\":\"ok\""},
		{"/api/v1/unknown", 404, "\"code\":\"not_found\""},
		{"/api/unknown", 404, "\"code\":\"not_found\""},
		{"/", 200, "<title>InfraLite</title>"},
		{"/containers/example", 200, "<title>InfraLite</title>"},
	} {
		rr := httptest.NewRecorder()
		Router(nil).ServeHTTP(rr, httptest.NewRequest("GET", tc.path, nil))
		if rr.Code != tc.status || !strings.Contains(rr.Body.String(), tc.body) {
			t.Errorf("%s: got %d %s", tc.path, rr.Code, rr.Body)
		}
	}
}
