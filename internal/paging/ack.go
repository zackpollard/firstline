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
func (s *Service) token(deliveryID string) string { return s.sign("page acknowledgement", deliveryID) }

func (s *Service) sign(purpose, deliveryID string) string {
	mac := hmac.New(sha256.New, s.d.Box.Derive(purpose))
	mac.Write([]byte(deliveryID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// PageButton is the value of a page's button in a chat. Everybody there can look it up, so it isn't
// the link's: that one works for whoever has it, and this only for an account that may press. Telegram
// takes 64 characters.
func (s *Service) PageButton(deliveryID string) string {
	const enough = 22 // 128 bits
	return deliveryID + "." + s.sign("page button", deliveryID)[:enough]
}

// Pressed finds the delivery that a button belongs to. Whether the account may press it is up to
// the caller.
func (s *Service) Pressed(ctx context.Context, value string) (domain.PageDelivery, error) {
	deliveryID, _, _ := strings.Cut(value, ".")
	if hmac.Equal([]byte(value), []byte(s.PageButton(deliveryID))) {
		return s.d.Store.PageDelivery(ctx, deliveryID)
	}
	return s.d.Store.DeliveryByAckHash(ctx, id.Hash(value)) // up to 0.12.1 a button had the link's value
}

func nameOf(u domain.User) string {
	if u.Name == "" {
		return u.Email
	}
	return u.Name
}

// movedError says where the incident of a page went. Other pages have just ended.
type movedError struct {
	error
	number int64
}

func (e movedError) Unwrap() error { return e.error }

// mergedAway is a movedError if the incident was merged into another one.
func (s *Service) mergedAway(i domain.Incident) error {
	to := i.MergedInto
	if to == nil {
		return nil
	}
	return movedError{domain.Conflict("Merged into #%d. %s", to.Number, s.room(to.Number)), to.Number}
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
		if err = s.mergedAway(i); err != nil {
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
		if err = s.note(ctx, domain.UserActor(userID), p, domain.Visible(nameOf(user))+" saw the page, "+ackSource(via), ""); err != nil {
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
{{if .Merged}}<a href="{{.URL}}">Open incident room</a>{{else if .Acked}}<p>Acknowledged by {{.Name}}.</p><a href="{{.URL}}">Open incident room</a>
{{else}}<p>{{.Body}}</p><form method="post"><button>Acknowledge</button></form>{{end}}</main></html>`))

func (s *Service) AckHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ack/{token}", s.ackPage)
	mux.HandleFunc("POST /ack/{token}", s.ackPage)
	mux.HandleFunc("POST /ack/{token}/arrived", s.arrivedHandler)
	return mux
}

type ackView struct {
	Title, Body, Name, URL string
	Acked, Merged          bool
}

func (s *Service) ackPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	// ntfy's web app and a console at another address press the button from there, and have to see
	// that it worked. The link is all it takes, and no cookie counts here, so this opens nothing.
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'")
	p, room, name, err := s.followLink(r)
	if strings.Contains(r.Header.Get("Accept"), "application/json") {
		s.ackAnswer(w, p, room, name, err)
		return
	}
	if moved, ok := errors.AsType[movedError](err); ok {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = ackTemplate.Execute(w, ackView{Title: fmt.Sprintf("Merged into #%d", moved.number), URL: s.room(moved.number), Merged: true})
		return
	}
	if err != nil {
		ackError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := ackTemplate.Execute(w, ackView{p.Title, p.Body, name, room, p.Status == domain.PageAcked, false}); err != nil {
		s.d.Log.Warn("Could not display the acknowledgement page")
	}
}

// followLink finds the page of a link, and acknowledges it if that's what was asked. It returns the
// address of its incident room too, and who acknowledged it. The error is a movedError if the
// incident was merged into another, also when that happened while the acknowledgement waited.
func (s *Service) followLink(r *http.Request) (p domain.Page, room, name string, err error) {
	ctx := r.Context()
	d, err := s.d.Store.DeliveryByAckHash(ctx, id.Hash(r.PathValue("token")))
	if err != nil {
		return p, "", "", err
	}
	// The link is as good as its owner's account. Looking tells whoever has it about the page, too.
	owner, err := s.d.Store.User(ctx, d.UserID)
	if err != nil {
		return p, "", "", err
	}
	if owner.Disabled {
		return p, "", "", domain.ErrForbidden
	}
	if p, err = s.d.Store.PageState(ctx, d.PageID); err != nil {
		return p, "", "", err
	}
	i, err := s.d.Store.Incident(ctx, p.IncidentID)
	if err != nil {
		return p, "", "", err
	}
	if err = s.mergedAway(i); err != nil {
		return p, "", "", err
	}
	last, err := s.d.Store.LatestPage(ctx, i.ID)
	if err != nil {
		return p, "", "", err
	}
	if last.ID != p.ID || p.Status == domain.PageCancelled || !i.Status.Open() || p.CreatedAt.Before(i.ActiveSince) {
		return p, "", "", domain.ErrConflict
	}
	if r.Method == http.MethodPost {
		updated, err := s.Ack(ctx, d.PageID, d.UserID, "the signed link")
		if err != nil {
			return p, "", "", err
		}
		p = *updated
	}
	name = "a former user"
	if p.AckedBy != nil {
		u, err := s.d.Store.User(ctx, *p.AckedBy)
		if err != nil {
			return p, "", "", err
		}
		name = nameOf(u)
	}
	return p, s.room(i.Number), name, nil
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
	mux.HandleFunc("POST /hooks/{kind}/{token}", s.callback)
	return mux
}

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := r.PathValue("token")
	kind := domain.ChannelKind(r.PathValue("kind"))
	e, ok := channels.Providers.Lookup(string(kind))
	if !ok || !e.Has("callback") {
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
	handler, ok := provider.Channel.(channels.Callback)
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var valid, ack bool
	if ok && r.URL.RawQuery == "" && r.ParseForm() == nil {
		valid, ack = handler.Callback(r.Header, r.PostForm)
	}
	if !valid {
		http.Error(w, "Invalid "+e.Provider.CallbackName+" signature.", http.StatusForbidden)
		return
	}
	if ack {
		_, err = s.Ack(ctx, d.PageID, d.UserID, e.Provider.CallbackName)
		if err != nil && !obsolete(err) {
			ackError(w, err)
			return
		}
	}
	var moved string
	if to, ok := errors.AsType[movedError](err); ok {
		moved = to.Error()
	}
	w.Header().Set("Content-Type", "application/xml")
	_, _ = fmt.Fprint(w, handler.Reply(ack, obsolete(err), moved)) //nolint:gosec // The adapter escapes the text in the XML.
}
