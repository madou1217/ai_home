package networkidentity

import (
	"context"
	"encoding/json"
	"github.com/madou1217/ai_home/core/network"
)

func (s *Store) LoadPaths(ctx context.Context) ([]network.Candidate, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,record FROM path_candidates ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	paths := make([]network.Candidate, 0)
	for rows.Next() {
		var id network.PathID
		var raw []byte
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var c network.Candidate
		if err = json.Unmarshal(raw, &c); err != nil {
			return nil, err
		}
		if c.ID != id {
			return nil, network.ErrPath
		}
		if err = c.Validate(); err != nil {
			return nil, err
		}
		paths = append(paths, c)
	}
	return paths, rows.Err()
}
func (s *Store) SavePath(ctx context.Context, c network.Candidate) error {
	if err := c.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	result, err := s.db.ExecContext(ctx, "INSERT INTO path_candidates(id,record) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET record=excluded.record WHERE path_candidates.record=excluded.record", c.ID, raw)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return network.ErrPath
	}
	return nil
}
func (s *Store) DeletePath(ctx context.Context, id network.PathID) error {
	_, err := s.db.ExecContext(ctx, "DELETE FROM path_candidates WHERE id=?", id)
	return err
}
