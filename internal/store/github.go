package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
	"github.com/zackpollard/firstline/internal/id"
	"github.com/zackpollard/firstline/internal/secretbox"
)

type GitHubApp struct {
	ID           int64  `json:"id"`
	Server       string `json:"server"`
	Installation int64  `json:"installation"`
	Name         string `json:"name"`
	Organisation bool   `json:"organisation,omitempty"`
	Owner        string `json:"owner"`
	Slug         string `json:"slug"`
	Account      string `json:"account"`
	Managed      bool   `json:"managed"`
	Revision     string `json:"revision"`
	KeyEnc       string `json:"-"`
}

func (s *Store) GitHubApp(ctx context.Context) (GitHubApp, error) {
	return one(ctx, s, func(r scanner) (a GitHubApp, err error) {
		err = r.Scan(jsonCol{&a}, &a.Revision, &a.KeyEnc)
		return
	}, "SELECT details,revision,key_enc FROM github_app WHERE singleton=1")
}

func (s *Store) PutGitHubApp(ctx context.Context, box *secretbox.Box, a GitHubApp) error {
	n, err := s.exec(ctx, "UPDATE github_app SET details=?,revision=?,key_enc=? WHERE singleton=1 AND revision=?", asJSON(a), id.New("gh"), a.KeyEnc, a.Revision)
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.Conflict("GitHub settings changed. Reload and try again.")
	}
	// Repository versions include the sealed credentials. Reseal only those using this app so outstanding approvals expire.
	rows, err := s.Repositories(ctx)
	if err != nil {
		return err
	}
	for _, v := range rows {
		changed := false
		if v.GitHubApp {
			raw, err := box.Open(v.ID, v.CredentialEnc)
			if err != nil {
				return err
			}
			v.CredentialEnc = box.Seal(v.ID, raw)
			changed = true
		}
		if v.Changes != nil && v.Changes.GitHubApp {
			v.TokenEnc = box.Seal(v.ID, "")
			changed = true
		}
		if changed {
			if err := s.PutRepository(ctx, v); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) StartGitHub(ctx context.Context, state, session, user, server, revision string, now int64) error {
	if _, err := s.exec(ctx, "DELETE FROM github_states WHERE expires<=?", now); err != nil {
		return err
	}
	_, err := s.exec(ctx, "INSERT INTO github_states VALUES (?,?,?,?,?,?)", id.Hash(state), session, user, now+3600, server, revision)
	return err
}

func (s *Store) FinishGitHub(ctx context.Context, state, session, user, revision string, now int64) (string, error) {
	// After a sign-in only the same admin can resume, and only once the original session has ended.
	return one(ctx, s, func(r scanner) (string, error) {
		var server string
		err := r.Scan(&server)
		return server, err
	}, `DELETE FROM github_states WHERE digest=? AND user_id=?
 AND (session_id=? OR NOT EXISTS (SELECT 1 FROM sessions WHERE id=github_states.session_id AND expires_at>?))
 AND expires>? AND revision=? RETURNING server`, id.Hash(state), user, session, now*1000, now, revision)
}
