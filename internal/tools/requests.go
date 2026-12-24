package tools

import (
	"context"
	"errors"
	"strings"

	"github.com/zackpollard/firstline/internal/core"
	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/requests"
)

type namedRequest struct {
	settings requests.Settings
	request  requests.Request
}

// reach finds the runner a request goes through, and nothing for one the server sends.
func (n *namedRequest) reach(ctx context.Context, s *requests.Service) (*domain.Runner, error) {
	if n.request.Runner == "" {
		return nil, nil
	}
	r, err := s.Reach(ctx, n.settings, n.request)
	if err != nil {
		return nil, asRefused(err)
	}
	return &r, nil
}

func asRefused(err error) error {
	var stopped requests.Stopped
	if errors.As(err, &stopped) {
		return refused(stopped)
	}
	return err
}

// Ready fails when a call may not go ahead any more. The runner hub asks right before it sends
// a command or a request, which can be long after the call was started and on another replica.
func (s *Service) Ready(ctx context.Context, call domain.ToolCall) error {
	_, err := s.stillAllowed(ctx, call)
	var no refused
	if errors.As(err, &no) {
		return requests.Stopped(no)
	}
	return err
}

// requestResult is how a request ended that its runner left an answer for.
func requestResult(output string, isError bool) result {
	res, err := requests.FromRunner(core.RunnerResult{Output: output, IsError: isError})
	return ended(core.RunnerResult{Output: res.Output, IsError: res.Failed, NotSent: err != nil && !errors.Is(err, requests.ErrLost)}, asRefused(err))
}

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
		from := settings.Plugins[r.Name]
		if from.Paused {
			continue
		}
		spec, err := settings.Spec(r)
		if err != nil {
			return nil, err
		}
		found = append(found, tool{spec: spec, request: &namedRequest{settings, r}, plugin: from.Plugin})
	}
	return found, nil
}
