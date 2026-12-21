package docker

import (
	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"net/http"
)

func platformRouter(s *Service) http.Handler {
	return platform.Router(func(r chi.Router) { s.Register(r) })
}
