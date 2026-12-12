package clipboard

import (
	"context"
	"slices"
	"strings"
)

// Status can report that this device is present without writing a heartbeat
// on every poll. Repair a missing registration or a changed hostname once.
func (s *Service) statusDevices(ctx context.Context, id string, devices []Device) (Device, []Device, error) {
	local := s.localDevice(id, s.clock().UnixMilli())
	i := slices.IndexFunc(devices, func(d Device) bool { return d.ID == id })
	if id == "" || i < 0 || devices[i].Name != local.Name || devices[i].Platform != local.Platform {
		registered, err := s.EnsureDevice(ctx)
		if err != nil {
			return Device{}, nil, err
		}
		rows, err := s.store.ListDevices(ctx)
		return registered, rows, err
	}
	rows := slices.Clone(devices)
	local.LastSeenAtMs = max(local.LastSeenAtMs, rows[i].LastSeenAtMs)
	rows[i] = local
	slices.SortFunc(rows, func(a, b Device) int {
		if a.LastSeenAtMs > b.LastSeenAtMs {
			return -1
		}
		if a.LastSeenAtMs < b.LastSeenAtMs {
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return local, rows, nil
}
