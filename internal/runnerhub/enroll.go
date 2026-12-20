package runnerhub

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"unicode/utf8"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/runnerproto"
)

func (h *Hub) enroll(w http.ResponseWriter, r *http.Request) {
	var in runnerproto.Enrollment
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || !utf8.Valid(b) || json.Unmarshal(b, &in) != nil || in.Version != runnerproto.Version || len(in.PublicKey) != ed25519.PublicKeySize || len(in.Token) > 256 || in.Token == "" {
		http.Error(w, "Invalid runner enrolment", http.StatusBadRequest)
		return
	}
	key, err := h.key(r.Context())
	if err != nil {
		http.Error(w, "Runner signing key unavailable", 500)
		return
	}
	var runner domain.Runner
	err = h.d.Store.Tx(r.Context(), func(ctx context.Context) error {
		var err error
		runner, err = h.d.Store.EnrollRunner(ctx, id.Hash(in.Token), base64.StdEncoding.EncodeToString(in.PublicKey))
		if err != nil {
			return err
		}
		if err := h.d.Store.AppendAudit(ctx, domain.System, "runner.enroll", "runner", runner.ID, nil); err != nil {
			return err
		}
		return h.changed(ctx, runner.ID)
	})
	switch {
	case errors.Is(err, domain.ErrConflict):
		http.Error(w, "A runner with that name already exists", http.StatusConflict)
	case errors.Is(err, domain.ErrForbidden):
		http.Error(w, "Unknown, used or expired runner token", http.StatusForbidden)
	case err != nil:
		http.Error(w, "Runner enrolment failed", http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(runnerproto.Identity{Version: runnerproto.Version, RunnerID: runner.ID, PublicKey: key.Public().(ed25519.PublicKey)})
	}
}
