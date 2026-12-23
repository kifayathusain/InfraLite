package compose

import (
	"context"
	"errors"
	"slices"

	"github.com/kifayathusain/InfraLite/internal/docker"
)

// ControlContainer scopes a lifecycle operation to one exact container in an imported project.
func (s *Service) ControlContainer(ctx context.Context, c docker.Container, action string, apply func() error) error {
	switch action {
	case "start", "stop", "restart", "pause", "resume":
	default:
		return docker.ErrOwnership
	}
	s.mutations.Lock()
	defer s.mutations.Unlock()
	p, err := scan(s.db.QueryRowContext(ctx, "SELECT "+cols+" FROM projects WHERE name=?", c.ComposeProject))
	if errors.Is(err, ErrNotFound) {
		return docker.ErrOwnership
	}
	if err != nil {
		return docker.ErrUnavailable
	}
	d, err := s.load(p.Name, p.Source)
	if err != nil || d.fingerprint != p.fingerprint {
		return docker.ErrOwnership
	}
	groups, err := s.groups(ctx)
	if err != nil {
		return docker.ErrUnavailable
	}
	members := groups[p.Name]
	if !slices.Equal(ids(members), p.observed) || matches(d.spec, members) != nil {
		return docker.ErrOwnership
	}
	for _, member := range members {
		if member.ID == c.ID && member.Service == c.ComposeService && member.State == c.State && !member.Protected {
			if apply == nil {
				return nil
			}
			return apply()
		}
	}
	return docker.ErrConflict
}
