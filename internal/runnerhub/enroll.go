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
		h.d.Log.Error("Could not read the runner signing key", "error", err)
		http.Error(w, "Runner signing key unavailable", http.StatusInternalServerError)
		return
	}
	hash, public := id.Hash(in.Token), base64.StdEncoding.EncodeToString(in.PublicKey)
	var runner domain.Runner
	err = h.d.Store.Tx(r.Context(), func(ctx context.Context) error {
		var err error
		runner, err = h.d.Store.EnrollRunner(ctx, hash, public)
		if err != nil {
			return err
		}
		if err := h.d.Store.AppendAudit(ctx, domain.System, "runner.enroll", "runner", runner.ID, runner.Name, nil); err != nil {
			return err
		}
		return h.changed(ctx, runner.ID)
	})
	if errors.Is(err, domain.ErrForbidden) {
		runner, err = h.d.Store.EnrolledRunner(r.Context(), hash, public)
	}
	switch {
	case errors.Is(err, domain.ErrConflict):
		http.Error(w, "A runner with that name already exists", http.StatusConflict)
	case errors.Is(err, domain.ErrNotFound):
		http.Error(w, "Unknown, used or expired runner token", http.StatusForbidden)
	case err != nil:
		h.d.Log.Error("Could not enrol a runner", "error", err)
		http.Error(w, "Runner enrolment failed", http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(runnerproto.Identity{Version: runnerproto.Version, RunnerID: runner.ID, PublicKey: key.Public().(ed25519.PublicKey)})
	}
}
