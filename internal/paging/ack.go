package paging

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/paging/channels"
)

// A retry can reconstruct the same link without storing the bearer token.
func (s *Service) token(deliveryID string) string {
	mac := hmac.New(sha256.New, s.d.Box.Derive("page acknowledgement"))
	mac.Write([]byte(deliveryID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func nameOf(u domain.User) string {
	if u.Name == "" {
		return u.Email
	}
	return u.Name
}

func (s *Service) Ack(ctx context.Context, pageID, userID, via string) (*domain.Page, error) {
	original, err := s.d.Store.PageState(ctx, pageID)
	if err != nil {
		return nil, err
	}
	var p domain.Page
	err = s.d.Store.Tx(ctx, func(ctx context.Context) error {
		i, err := s.d.Store.LockPagingIncident(ctx, original.IncidentID)
		if err != nil {
			return err
		}
		p, err = s.d.Store.LatestPage(ctx, i.ID)
		if err != nil {
			return err
		}
		if p.ID != pageID || !i.Status.Open() || p.CreatedAt.Before(i.ActiveSince) || p.Status == domain.PageCancelled {
			return domain.Conflict("This page is no longer waiting for an acknowledgement.")
		}
		if p.Status == domain.PageAcked {
			return nil
		}
		user, err := s.d.Store.User(ctx, userID)
		if err != nil {
			return err
		}
		if user.Disabled {
			return domain.ErrForbidden
		}
		if p.Status == domain.PageActive && p.NextAt == nil {
			if err = s.sentNote(ctx, p); err != nil {
				return err
			}
		}
		old := p
		now := s.d.Clock.Now()
		p.Status, p.NextAt, p.AckedAt, p.AckedBy, p.EndedAt, p.UpdatedAt = domain.PageAcked, nil, &now, &userID, &now, now
		if err = s.d.Store.SavePage(ctx, old, p); err != nil {
			return err
		}
		if err = s.d.Store.StopPageDeliveries(ctx, p); err != nil {
			return err
		}
		if err = s.note(ctx, domain.UserActor(userID), p, domain.Visible(nameOf(user))+" has it, "+ackSource(via), ""); err != nil {
			return err
		}
		if err = s.d.Conversation.Send(ctx, domain.Message{IncidentID: i.ID, Direction: domain.ToAgent, Kind: domain.MessageAck, AuthorID: userID, RefID: p.ID, Body: nameOf(user) + " acknowledged the page."}); err != nil {
			return err
		}
		return s.changed(ctx, p)
	})
	if err != nil {
		return nil, err
	}
	p.Deliveries, err = s.d.Store.PageDeliveries(ctx, p.ID)
	return &p, err
}

var ackTemplate = template.Must(template.New("ack").Parse(`<!doctype html>
<html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Firstline · {{.Title}}</title>
<style>body{font:1.1rem/1.5 system-ui;margin:10vh auto;padding:0 1.25rem;max-width:34rem;color:#182536}p{white-space:pre-wrap;overflow-wrap:anywhere}button{font:inherit;color:white;background:#174f46;border:0;border-radius:.4rem;padding:.8rem 1.4rem;cursor:pointer}a{color:#174f46}</style>
<main>Firstline<h1>{{.Title}}</h1>
{{if .Acked}}<p>Acknowledged by {{.Name}}.</p><a href="{{.URL}}">Open incident room</a>
{{else}}<p>{{.Body}}</p><form method="post"><button>Acknowledge</button></form>{{end}}</main></html>`))

func (s *Service) AckHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ack/{token}", s.ackPage)
	mux.HandleFunc("POST /ack/{token}", s.ackPage)
	return mux
}

func (s *Service) ackPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	ctx := r.Context()
	d, err := s.d.Store.DeliveryByAckHash(ctx, id.Hash(r.PathValue("token")))
	if err != nil {
		ackError(w, err)
		return
	}
	p, err := s.d.Store.PageState(ctx, d.PageID)
	if err != nil {
		ackError(w, err)
		return
	}
	i, err := s.d.Store.Incident(ctx, p.IncidentID)
	if err != nil {
		ackError(w, err)
		return
	}
	last, err := s.d.Store.LatestPage(ctx, i.ID)
	if err != nil {
		ackError(w, err)
		return
	}
	if last.ID != p.ID || p.Status == domain.PageCancelled || !i.Status.Open() || p.CreatedAt.Before(i.ActiveSince) {
		ackError(w, domain.ErrConflict)
		return
	}
	if r.Method == http.MethodPost {
		updated, err := s.Ack(ctx, d.PageID, d.UserID, "the signed link")
		if err != nil {
			ackError(w, err)
			return
		}
		p = *updated
	}
	name := "a former user"
	if p.AckedBy != nil {
		u, err := s.d.Store.User(ctx, *p.AckedBy)
		if err != nil {
			ackError(w, err)
			return
		}
		name = nameOf(u)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ackTemplate.Execute(w, struct {
		Title, Body, Name, URL string
		Acked                  bool
	}{p.Title, p.Body, name, s.room(i.Number), p.Status == domain.PageAcked}); err != nil {
		s.d.Log.Warn("Could not display the acknowledgement page")
	}
}

func ackError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrConflict):
		http.Error(w, "This page has ended, so nothing was acknowledged: the incident was resolved, or a newer page replaced it. Open Firstline to see where it stands.", http.StatusNotFound)
	case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrForbidden):
		http.Error(w, "This acknowledgement link isn't valid. Sign in to Firstline to acknowledge the page.", http.StatusNotFound)
	default:
		http.Error(w, "Could not load the page. Try again.", http.StatusInternalServerError)
	}
}

func (s *Service) HookHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hooks/{kind}/{token}", s.twilio)
	return mux
}

func (s *Service) twilio(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := r.PathValue("token")
	kind := domain.ChannelKind(r.PathValue("kind"))
	if kind != domain.ChannelTwilioVoice && kind != domain.ChannelTwilioSMS {
		http.NotFound(w, r)
		return
	}
	d, err := s.d.Store.DeliveryByAckHash(ctx, id.Hash(token))
	if err != nil || d.ChannelKind != kind || d.ChannelID == nil {
		http.NotFound(w, r)
		return
	}
	ch, err := s.d.Store.Channel(ctx, *d.ChannelID)
	if err != nil {
		ackError(w, err)
		return
	}
	provider, err := s.provider(ctx, ch, token)
	if err != nil {
		ackError(w, err)
		return
	}
	tw, ok := provider.(channels.Twilio)
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if !ok || r.URL.RawQuery != "" || r.ParseForm() != nil || !tw.ValidSignature(r.PostForm, r.Header.Get("X-Twilio-Signature")) {
		http.Error(w, "Invalid Twilio signature.", http.StatusForbidden)
		return
	}
	ack := r.PostForm.Get("Digits") == "1"
	if !tw.Voice {
		ack = r.PostForm.Get("From") == tw.To && r.PostForm.Get("To") == tw.From && strings.EqualFold(strings.TrimSpace(r.PostForm.Get("Body")), "ack")
	}
	reply := "<Response/>"
	if ack {
		said := "Acknowledged."
		if _, err = s.Ack(ctx, d.PageID, d.UserID, "Twilio"); obsolete(err) {
			said = "This did not count. The page has ended. Check the incident room."
		} else if err != nil {
			ackError(w, err)
			return
		}
		if tw.Voice {
			reply = "<Response><Say>" + said + "</Say></Response>"
		}
	}
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprint(w, reply)
}
