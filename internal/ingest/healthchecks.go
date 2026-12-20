package ingest

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// HealthchecksTemplate is the POST body for both up and down notifications.
const HealthchecksTemplate = `{"code":"$CODE","name":"$NAME","status":"$STATUS","now":"$NOW","tags":"$TAGS"}`

func healthchecks(body []byte, _ http.Header, _ json.RawMessage) ([]domain.Signal, error) {
	p, err := fields(body)
	if err != nil {
		return nil, err
	}
	sig := domain.Signal{ExternalKey: scalar(p["code"]), Name: scalar(p["name"])}
	if sig.ExternalKey == "" {
		return nil, domain.Invalid("code", "is required")
	}
	switch strings.ToLower(scalar(p["status"])) {
	case "down":
		sig.State = domain.CheckFiring
	case "up":
		sig.State = domain.CheckOK
	default:
		return nil, domain.Invalid("status", "expected up or down")
	}
	if tags := scalar(p["tags"]); tags != "" {
		sig.Labels = map[string]string{"tags": tags}
		for tag := range strings.FieldsSeq(tags) {
			if k, v, ok := strings.Cut(tag, "="); ok {
				sig.Labels[k] = v
			}
		}
	}
	sig.OccurredAt, err = eventTime(p["now"])
	if err != nil {
		return nil, err
	}
	return []domain.Signal{sig}, nil
}
