package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/redact"
)

// platformTool is one of Firstline's own tools. It changes things only through the core
// interfaces, all of which join the transaction it runs in.
type platformTool struct {
	spec          domain.ToolSpec
	needsIncident bool
	needsOpen     bool // the incident has to be open, and stays so while the tool runs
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

// data answers with something read from the database.
func data(v any) (answer, error) { return maskedData(v, redact.JSON) }

// maskedData masks here so that whoever limits the size sees what the model will.
func maskedData(v any, mask func(raw []byte) (string, error)) (answer, error) {
	raw, err := canonical(v)
	if err != nil {
		return answer{}, err
	}
	text, err := mask(raw)
	return answer{text: text, untrusted: true}, err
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
	t := onIncident(name, description, schema, run)
	t.needsOpen = true
	return t
}

func (s *Service) platformTools() []platformTool {
	tools := s.lookupTools()
	tools = append(tools, s.memoryTools()...)
	tools = append(tools, s.recordTools()...)
	tools = append(tools, s.suggestTools()...)
	return append(tools, s.peopleTools()...)
}
