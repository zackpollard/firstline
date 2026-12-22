// Package kuma receives notifications from Uptime Kuma.
package kuma

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"

	"github.com/zackpollard/firstline/internal/ingest/sources"
	"github.com/zackpollard/firstline/internal/integration"
)

func parse(_ context.Context, r sources.Request) ([]sources.Signal, error) {
	data, err := payload(r)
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
	if err := sources.JSON(data, &p); err != nil {
		return nil, err
	}
	if string(p.Heartbeat) == "null" {
		if p.Monitor != nil {
			return nil, nil
		}
		return []sources.Signal{{Heartbeat: true}}, nil
	}
	var beat struct {
		Status any
		Time   any
		Msg    string
	}
	if len(p.Heartbeat) == 0 || sources.JSON(p.Heartbeat, &beat) != nil {
		return nil, integration.Invalid("heartbeat", "expected an object or null")
	}
	if p.Monitor == nil || sources.Scalar(p.Monitor.ID) == "" {
		return nil, integration.Invalid("monitor.id", "is required")
	}
	sig := sources.Signal{ExternalKey: sources.Scalar(p.Monitor.ID), Name: p.Monitor.Name, URL: p.Monitor.URL, Summary: p.Msg}
	if sig.Summary == "" {
		sig.Summary = beat.Msg
	}
	// Kuma's default for monitors that don't have a URL.
	if sig.URL == "https://" || sig.URL == "http://" {
		sig.URL = ""
	}
	switch sources.Scalar(beat.Status) {
	case "0":
		sig.State = sources.Firing
	case "1", "3":
		sig.State = sources.OK
	case "2":
		return nil, nil
	default:
		return nil, integration.Invalid("heartbeat.status", "expected 0, 1, 2 or 3")
	}
	sig.OccurredAt, err = sources.Time(beat.Time)
	if err != nil {
		return nil, err
	}
	return []sources.Signal{sig}, nil
}

// payload finds the JSON, which Kuma can also send in a form.
func payload(r sources.Request) ([]byte, error) {
	media, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media == "multipart/form-data" {
		reader := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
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
		return nil, integration.Invalid("data", "expected the Kuma form field containing JSON")
	}
	return r.Body, nil
}

//go:embed testdata/kuma.json
var example []byte

func Definition() sources.Definition {
	return sources.Definition{
		Info: integration.Info{
			Kind: "kuma", Name: "Uptime Kuma", Description: "Every monitor becomes a check.", Docs: "internal/ingest/README.md#uptime-kuma",
			Display: integration.Display{Guide: &integration.Guide{
				Steps: []integration.Step{
					{Say: "In Uptime Kuma, open **Settings**, then **Notifications**, and choose **Setup Notification**."},
					{Say: "Choose **Webhook** as the type, and paste this as the **Post URL**.", Code: &integration.Code{Label: "Post URL", Text: "{{address}}"}},
					{Say: "Leave the method on **POST** and the request body on **Preset - application/json**."},
					{Say: "Turn on **Default enabled** and **Apply on all existing monitors**, then save."},
				},
				Test: integration.Step{Say: "Press **Test** in Kuma. This source then shows that it was heard from. Each check turns up the first time its monitor goes down or comes back."},
			}},
		},
		Parse:   parse,
		Headers: []string{"Content-Type"},
		Example: example,
	}
}
