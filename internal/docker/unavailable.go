package docker

import "context"

type Unavailable struct{}

func (Unavailable) Containers(context.Context) ([]Container, error) { return nil, ErrUnavailable }
func (Unavailable) Container(context.Context, string) (Container, error) {
	return Container{}, ErrUnavailable
}
func (Unavailable) Images(context.Context) ([]Item, error)   { return nil, ErrUnavailable }
func (Unavailable) Volumes(context.Context) ([]Item, error)  { return nil, ErrUnavailable }
func (Unavailable) Networks(context.Context) ([]Item, error) { return nil, ErrUnavailable }
