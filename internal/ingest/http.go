package ingest

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/ingest/sources"
)

func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /ingest/{token}", s.receive)
	return mux
}

func (s *Service) receive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	hash := id.Hash(r.PathValue("token"))
	src, err := s.Store.SourceByTokenHash(ctx, hash)
	if err != nil || !src.Enabled || src.Kind == domain.SourceBuiltin {
		s.failure(w, r, src.ID, err)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
		http.Error(w, "The request body exceeds 1 MiB", http.StatusRequestEntityTooLarge)
		return
	}
	if err != nil {
		http.Error(w, "Could not read the request body", http.StatusBadRequest)
		return
	}
	if e, _ := sources.Providers.Lookup(string(src.Kind)); e.Has("query") && len(body) == 0 {
		body = []byte(r.URL.RawQuery)
		if len(body) > maxBody {
			http.Error(w, "The query exceeds 1 MiB", http.StatusRequestEntityTooLarge)
			return
		}
	}
	var dropped bool
	err = s.Store.RetryTx(ctx, func(ctx context.Context) error {
		// The token or mapping may have changed while the body was arriving.
		current, err := s.Store.LockSourceByHash(ctx, hash)
		if err != nil {
			return err
		}
		if !current.Enabled || current.ID != src.ID {
			return domain.ErrNotFound
		}
		signals, err := decodeRequest(ctx, body, r.Header, current)
		if err != nil {
			return err
		}
		dropped, err = s.record(ctx, current, string(body), signals)
		return err
	})
	if err != nil {
		s.failure(w, r, src.ID, err)
		return
	}
	if dropped {
		http.Error(w, checkLimitMessage, http.StatusUnprocessableEntity)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (s *Service) failure(w http.ResponseWriter, r *http.Request, sourceID string, err error) {
	if err == nil || errors.Is(err, domain.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if invalid, ok := errors.AsType[*domain.InvalidError](err); ok {
		// Most senders don't show the answer, so leave a trace here too. It never quotes the payload.
		s.Log.Warn("Refused an alert", "source", sourceID, "reason", invalid.Error())
		http.Error(w, invalid.Error(), http.StatusBadRequest)
		return
	}
	s.Log.Error("Could not record an alert", "source", sourceID, "error", err)
	http.Error(w, "Could not record the alert", http.StatusInternalServerError)
}
