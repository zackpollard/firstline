package subscribe

import (
	"context"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/mail"
	"slices"
	"strings"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
)

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /subscribe", s.signup)
	mux.HandleFunc("GET /subscribe/{token}", s.link)
	mux.HandleFunc("POST /subscribe/{token}", s.link)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

// open reports whether people can subscribe, and answers the request if they can't.
func (s *Service) open(w http.ResponseWriter, r *http.Request) bool {
	cfg, err := s.Settings.Settings(r.Context())
	if err != nil {
		http.Error(w, "Could not read subscription settings", 500)
		return false
	}
	if !cfg.StatusPage.Subscriptions || s.Mailer == nil || !s.Mailer.Enabled() {
		http.NotFound(w, r)
		return false
	}
	return true
}

func (s *Service) signup(w http.ResponseWriter, r *http.Request) {
	if !s.open(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid subscription form", 400)
		return
	}
	address := strings.ToLower(strings.TrimSpace(r.PostForm.Get("email")))
	parsed, err := mail.ParseAddress(address)
	if len(address) > maxTarget || err != nil || parsed.Address != address || strings.ContainsAny(address, "\r\n") {
		http.Error(w, "Enter a valid email address", 400)
		return
	}
	components := append(r.PostForm["components"], r.PostForm["component"]...)
	slices.Sort(components)
	components = slices.Compact(components)
	ctx := r.Context()
	err = s.Store.Tx(ctx, func(ctx context.Context) error {
		ok, err := s.Store.AllowSignup(ctx, "client:"+s.Client(r), 20)
		if err != nil || !ok {
			return err
		}
		ok, err = s.Store.AllowSignup(ctx, "address:"+address, 3)
		if err != nil || !ok {
			return err
		}
		if err := s.validateComponents(ctx, components, false); err != nil {
			return err
		}
		return s.requestConfirmation(ctx, address, components)
	})
	if err != nil {
		if _, ok := errors.AsType[*domain.InvalidError](err); ok {
			http.Error(w, "Unknown component", 400)
			return
		}
		http.Error(w, "Could not save the subscription", 500)
		return
	}
	_, _ = fmt.Fprintln(w, "If the address needs confirmation, a link will arrive by email.")
}

func (s *Service) link(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hash := id.Hash(r.PathValue("token"))
	sub, err := s.Store.SubscriptionByToken(ctx, hash)
	change := errors.Is(err, domain.ErrNotFound)
	if change {
		sub, err = s.Store.SubscriptionChange(ctx, hash)
	}
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Could not read the subscription", 500)
		return
	}
	// Unsubscribing works even while signing up is switched off.
	confirm := change || sub.ConfirmedAt == nil
	if confirm && !s.open(w, r) {
		return
	}
	action := "Confirm subscription"
	description := ""
	if confirm {
		description, err = s.describeChoice(ctx, sub.Components)
		if errors.Is(err, domain.ErrNotFound) {
			http.Error(w, "A selected component is no longer public. Sign up again to choose other components.", http.StatusGone)
			return
		}
		if err != nil {
			http.Error(w, "Could not read the components", 500)
			return
		}
	} else {
		action = "Unsubscribe"
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; frame-ancestors 'none'")
		_, _ = fmt.Fprintf(w, `<!doctype html><html lang="en"><title>%s</title><h1>%s</h1><p>%s</p><form method="post"><button>%s</button></form></html>`, action, action, html.EscapeString(description), action)
		return
	}
	message := "You have unsubscribed."
	if confirm {
		accept := s.Store.ConfirmSubscription
		if change {
			accept = s.Store.AcceptSubscriptionChange
		}
		err = accept(ctx, sub.ID, hash, id.Hash(s.token(sub.ID, true)))
		message = "Your subscription is confirmed."
	} else {
		err = s.Store.DeleteSubscription(ctx, sub.ID)
	}
	if errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "Could not change the subscription", 500)
		return
	}
	_, _ = fmt.Fprintln(w, message)
}
