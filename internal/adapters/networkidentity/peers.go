package networkidentity

import (
	"context"
	"encoding/json"

	"github.com/madou1217/ai_home/core/network"
)

// ListPeers returns public trust records, never the installation private key.
func (s *Store) ListPeers(ctx context.Context) ([]network.TrustRecord, error) {
	release, err := s.acquireRead()
	if err != nil {
		return nil, err
	}
	defer release()
	rows, err := s.readers.QueryContext(ctx, "SELECT node_id,record,epoch FROM peer_trust ORDER BY node_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records := make([]network.TrustRecord, 0)
	for rows.Next() {
		var id network.NodeID
		var raw []byte
		var epoch uint64
		if err = rows.Scan(&id, &raw, &epoch); err != nil {
			return nil, err
		}
		var r network.TrustRecord
		if err = json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		if r.Node != id || r.Epoch != epoch {
			return nil, network.ErrEpoch
		}
		if err = network.ValidateTrustRecord(r); err != nil {
			return nil, err
		}
		records = append(records, r)
	}
	return records, rows.Err()
}
