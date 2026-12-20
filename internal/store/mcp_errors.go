package store

import "context"

// NoteMCPServerError records how the last contact with a server went, without
// touching its settings. An empty message means it went well.
func (s *Store) NoteMCPServerError(ctx context.Context, serverID, lastError string) error {
	_, err := s.exec(ctx, `UPDATE mcp_servers SET last_error = ? WHERE id = ?`, lastError, serverID)
	return err
}
