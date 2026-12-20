package ingest

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
)

// HealthchecksTemplate is the POST body for both up and down notifications.
// Healthchecks doesn't escape what it fills in, except in $NAME_JSON.
const HealthchecksTemplate = `{"code":"$CODE","name":$NAME_JSON,"slug":"$SLUG","status":"$STATUS","now":"$NOW","tags":"$TAGS"}`

func healthchecks(body []byte, _ http.Header, _ json.RawMessage) ([]domain.Signal, error) {
	p, err := fields(body)
	if err != nil {
		return nil, err
	}
	tags, tagged := p["tags"]
	// The test button reports a made-up check as down, under a new code each time, and never
	// as up. Unlike a real check called TEST, it has no slug.
	if p["name"] == "TEST" && p["slug"] == "" && tags == "" {
		return []domain.Signal{{Heartbeat: true}}, nil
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
	if tagged {
		sig.Labels = map[string]string{}
		if tags := scalar(tags); tags != "" {
			sig.Labels["tags"] = tags
		}
		for tag := range strings.FieldsSeq(scalar(tags)) {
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
