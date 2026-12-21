package platform

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/webui"
)

func JSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func Problem(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	JSON(w, status, map[string]any{"code": code, "message": message, "requestId": w.Header().Get("X-Request-ID"), "fields": map[string]string{}})
}

func Router(register func(chi.Router), middleware ...func(http.Handler) http.Handler) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware...)
	missing := func(w http.ResponseWriter, req *http.Request) {
		Problem(w, req, 404, "not_found", "API route not found.")
	}
	r.Route("/api/v1", func(api chi.Router) {
		api.Get("/health", func(w http.ResponseWriter, _ *http.Request) { JSON(w, 200, map[string]string{"status": "ok"}) })
		if register != nil {
			register(api)
		}
	})
	spa := webui.Handler()
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api" || strings.HasPrefix(req.URL.Path, "/api/") {
			missing(w, req)
			return
		}
		spa.ServeHTTP(w, req)
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		Problem(w, req, 405, "method_not_allowed", "Method not allowed.")
	})
	return r
}
