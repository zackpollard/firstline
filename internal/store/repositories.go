package store

import (
	"context"

	"github.com/zackpollard/firstline/internal/domain"
)

const repositoryCols = "id, name, url, branch, description, credential_enc, hidden, managed, changes, token_enc, github_app"

func scanRepository(r scanner) (v domain.Repository, err error) {
	err = r.Scan(&v.ID, &v.Name, &v.URL, &v.Branch, &v.Description, &v.CredentialEnc, jsonCol{&v.Hidden}, &v.Managed, jsonCol{&v.Changes}, &v.TokenEnc, &v.GitHubApp)
	v.Public = v.CredentialEnc == ""
	return v, err
}

func (s *Store) Repositories(ctx context.Context) ([]domain.Repository, error) {
	return all(ctx, s, scanRepository, "SELECT "+repositoryCols+" FROM repositories ORDER BY name")
}

func (s *Store) Repository(ctx context.Context, id string) (domain.Repository, error) {
	return one(ctx, s, scanRepository, "SELECT "+repositoryCols+" FROM repositories WHERE id = ?", id)
}

func (s *Store) PutRepository(ctx context.Context, v domain.Repository) error {
	_, err := s.exec(ctx, `INSERT INTO repositories (`+repositoryCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET name = excluded.name, url = excluded.url, branch = excluded.branch, description = excluded.description,
		credential_enc = excluded.credential_enc, hidden = excluded.hidden, managed = excluded.managed, changes=excluded.changes, token_enc=excluded.token_enc,github_app=excluded.github_app`,
		v.ID, v.Name, v.URL, v.Branch, v.Description, v.CredentialEnc, asJSON(v.Hidden), v.Managed, asJSON(v.Changes), v.TokenEnc, v.GitHubApp)
	return err
}

func (s *Store) DeleteRepository(ctx context.Context, id string) error {
	return s.execOne(ctx, "DELETE FROM repositories WHERE id = ?", id)
}
