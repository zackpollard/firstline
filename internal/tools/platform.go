package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// platformTool is one of Firstline's own tools. It changes things only through the core
// interfaces, all of which join the transaction it runs in.
type platformTool struct {
	spec          domain.ToolSpec
	needsIncident bool
	run           func(ctx context.Context, c platformCall) (answer, error)
}

type platformCall struct {
	call     domain.ToolCall
	incident *domain.Incident // set for tools that need one, and otherwise when the caller has one
}

// answer is what a platform tool says. Only Firstline's own fixed sentences and
// runbooks are trusted; anything read from the database was written by someone else.
type answer struct {
	text      string
	untrusted bool
}

func confirm(format string, args ...any) (answer, error) {
	return answer{text: fmt.Sprintf(format, args...)}, nil
}

var jsonText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// data answers with something read from the database. Secrets are masked in each text on
// its own first, because inside JSON its quotes are escaped and no longer look the same.
func data(v any) (answer, error) {
	raw, err := canonical(v)
	if err != nil {
		return answer{}, err
	}
	raw = jsonText.ReplaceAllFunc(raw, func(quoted []byte) []byte {
		var text string
		if json.Unmarshal(quoted, &text) != nil || redact.Secrets(text) == text {
			return quoted
		}
		masked, err := canonical(redact.Secrets(text))
		if err != nil {
			return []byte(`""`)
		}
		return masked
	})
	return answer{text: string(raw), untrusted: true}, nil
}

// define makes a tool that takes arguments of type A, already checked against schema.
func define[A any](name, description, schema string, run func(ctx context.Context, c platformCall, a A) (answer, error)) platformTool {
	return platformTool{
		spec: domain.ToolSpec{Name: name, Description: description, Class: domain.ClassPlatform, Schema: json.RawMessage(schema)},
		run: func(ctx context.Context, c platformCall) (answer, error) {
			var a A
			if err := json.Unmarshal(c.call.Args, &a); err != nil {
				return answer{}, fmt.Errorf("arguments of %s: %w", name, err)
			}
			return run(ctx, c, a)
		},
	}
}

// onIncident is define for a tool that works on one incident.
func onIncident[A any](name, description, schema string, run func(ctx context.Context, c platformCall, a A) (answer, error)) platformTool {
	t := define(name, description, schema, run)
	t.needsIncident = true
	return t
}

// whileOpen is onIncident for a tool that makes no sense once the incident is resolved.
func whileOpen[A any](name, description, schema string, run func(ctx context.Context, c platformCall, a A) (answer, error)) platformTool {
	return onIncident(name, description, schema, func(ctx context.Context, c platformCall, a A) (answer, error) {
		if !c.incident.Status.Open() {
			return answer{}, domain.Invalid("", "Incident %d is resolved, so this no longer applies.", c.incident.Number)
		}
		return run(ctx, c, a)
	})
}

func (s *Service) platformTools() []platformTool {
	tools := s.lookupTools()
	tools = append(tools, s.recordTools()...)
	return append(tools, s.peopleTools()...)
}
