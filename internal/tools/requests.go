package tools

import (
	"context"
	"strings"

	"github.com/zackpollard/firstline/internal/requests"
)

type namedRequest struct {
	settings requests.Settings
	request  requests.Request
}

// settingsChanged is for a call to a request that isn't what it was when somebody asked for it.
const settingsChanged = refused("the request's settings changed")

func isRequest(name string) bool { return strings.HasPrefix(name, "request_") && !isExternal(name) }

func (s *Service) requestTools(ctx context.Context) ([]tool, error) {
	if s.Requests == nil {
		return nil, nil
	}
	settings, err := s.Requests.Load(ctx)
	if err != nil {
		return nil, err
	}
	var found []tool
	for _, r := range settings.Requests {
		spec, err := settings.Spec(r)
		if err != nil {
			return nil, err
		}
		found = append(found, tool{spec: spec, request: &namedRequest{settings, r}})
	}
	return found, nil
}
