package ingest

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"

	"github.com/zackpollard/firstline/internal/domain"
)

func kuma(body []byte, h http.Header, _ json.RawMessage) ([]domain.Signal, error) {
	data, err := kumaBody(body, h)
	if err != nil {
		return nil, err
	}
	var p struct {
		Heartbeat json.RawMessage
		Monitor   *struct {
			ID        any
			Name, URL string
		}
		Msg string
	}
	if err := jsonBody(data, &p); err != nil {
		return nil, err
	}
	if string(p.Heartbeat) == "null" {
		if p.Monitor != nil {
			return nil, nil
		}
		return []domain.Signal{{Heartbeat: true}}, nil
	}
	var beat struct {
		Status any
		Time   any
		Msg    string
	}
	if len(p.Heartbeat) == 0 || jsonBody(p.Heartbeat, &beat) != nil {
		return nil, domain.Invalid("heartbeat", "expected an object or null")
	}
	if p.Monitor == nil || scalar(p.Monitor.ID) == "" {
		return nil, domain.Invalid("monitor.id", "is required")
	}
	sig := domain.Signal{ExternalKey: scalar(p.Monitor.ID), Name: p.Monitor.Name, URL: p.Monitor.URL, Summary: p.Msg}
	if sig.Summary == "" {
		sig.Summary = beat.Msg
	}
	switch scalar(beat.Status) {
	case "0":
		sig.State = domain.CheckFiring
	case "1", "3":
		sig.State = domain.CheckOK
	case "2":
		return nil, nil
	default:
		return nil, domain.Invalid("heartbeat.status", "expected 0, 1, 2 or 3")
	}
	sig.OccurredAt, err = eventTime(beat.Time)
	if err != nil {
		return nil, err
	}
	return []domain.Signal{sig}, nil
}

func kumaBody(body []byte, h http.Header) ([]byte, error) {
	media, params, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if media == "multipart/form-data" {
		reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
		for {
			part, err := reader.NextPart()
			if err != nil {
				break
			}
			if part.FormName() == "data" {
				data, err := io.ReadAll(part)
				if err != nil {
					break
				}
				return data, nil
			}
		}
		return nil, domain.Invalid("data", "expected the Kuma form field containing JSON")
	}
	if bytes.HasPrefix(body, []byte("{")) {
		return body, nil
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, domain.Invalid("body", "could not read the Kuma form")
	}
	if form.Has("data") {
		return []byte(form.Get("data")), nil
	}
	data, err := json.Marshal(struct {
		Monitor   json.RawMessage
		Heartbeat json.RawMessage
		Msg       string
	}{json.RawMessage(form.Get("monitor")), json.RawMessage(form.Get("heartbeat")), form.Get("msg")})
	if err != nil {
		return nil, domain.Invalid("body", "expected monitor and heartbeat JSON")
	}
	return data, nil
}
