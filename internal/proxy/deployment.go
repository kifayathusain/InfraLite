package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/kifayathusain/InfraLite/internal/applications"
)

func (s *Service) CheckPublication(ctx context.Context, network string, domains *applications.Domains) error {
	if domains == nil {
		return nil
	}
	if !s.canWrite() {
		return ErrUnavailable
	}
	c := s.inspect(ctx)
	if c.view.ReadOnly {
		return ErrUnsafe
	}
	if !slices.Contains(c.target.Networks, network) {
		return ErrInvalid
	}
	r := Route{Domain: domains.Domain, Aliases: domains.Aliases, TLS: domains.TLS}
	if len(r.Aliases) > 20 || s.protectedRoute(r) {
		return ErrInvalid
	}
	seen := map[string]bool{}
	for _, name := range stringsOf(r) {
		if !validDomain(name) || seen[name] {
			return ErrInvalid
		}
		seen[name] = true
	}
	if r.TLS != "" && !slices.Contains([]string{"auto", "http", "internal"}, r.TLS) {
		return ErrInvalid
	}
	return nil
}
func (s *Service) Publish(ctx context.Context, jobID, actor string, request applications.PublishRequest) (applications.Publication, error) {
	var result applications.Publication
	if !s.canWrite() || !hexID.MatchString(request.AppID) {
		return result, ErrUnavailable
	}
	m := s.mutate
	m.mu.Lock()
	defer m.mu.Unlock()
	c := s.inspect(ctx)
	if c.view.ReadOnly {
		return result, ErrUnsafe
	}
	saved, err := managed(c.files.files)
	if err != nil {
		return result, err
	}
	var owned Route
	for _, r := range saved {
		if r.Owner == request.AppID {
			if owned.ID != "" {
				return result, ErrUnsafe
			}
			owned = r
		}
	}
	in := Proposal{Action: "delete", Route: owned}
	if request.Domains == nil {
		if owned.ID == "" {
			return result, nil
		}
	} else {
		if !slices.Contains(c.target.Networks, request.NetworkID) {
			return result, ErrInvalid
		}
		in = Proposal{Action: "save", Route: Route{ID: owned.ID, Owner: request.AppID, Domain: request.Domains.Domain, Aliases: request.Domains.Aliases, TLS: request.Domains.TLS, Enabled: true, ContainerID: request.ContainerID, Port: request.Port, ProbePath: request.HealthPath}}
	}
	p, err := s.prepareFor(ctx, in, request.AppID)
	if err != nil {
		return result, err
	}
	state := s.commit(ctx, p, jobID, actor)
	if state.State != "succeeded" {
		return applications.Publication{NeedsReview: state.State == "needs_review"}, errors.New(state.Message)
	}
	var raw string
	if err = m.db.QueryRowContext(ctx, "SELECT id,certificates FROM proxy_revisions WHERE job_id=? AND state='applied'", jobID).Scan(&result.Revision, &raw); err != nil {
		return applications.Publication{NeedsReview: true}, ErrUnavailable
	}
	if request.Domains != nil {
		result.DNS = "unverified"
		result.Certificate = "unknown"
		result.Certificate = certificateOf(raw, request.Domains.Domain)
	}
	return result, nil
}
func (s *Service) UndoPublication(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	if !s.canWrite() {
		return ErrUnavailable
	}
	s.mutate.mu.Lock()
	defer s.mutate.mu.Unlock()
	j, err := s.loadJournal(id)
	if err != nil {
		return err
	}
	c := s.inspect(ctx)
	if c.view.ReadOnly || !sameTarget(c.target, j) || !fileMapEqual(c.files.files, j.After) {
		return ErrDrift
	}
	recover, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	if err = s.restoreFiles(recover, j); err != nil {
		s.record(recover, id, "needs_review", "Application compensation could not verify restoration of the previous route.", nil)
		return err
	}
	if !s.record(recover, id, "rolled_back", "Application compensation restored the previous route.", nil) {
		return ErrUnavailable
	}
	return nil
}

func certificateOf(raw, host string) string {
	var certificates map[string]string
	if json.Unmarshal([]byte(raw), &certificates) == nil && certificates[host] == "verified" {
		return "verified"
	}
	return "unknown"
}
