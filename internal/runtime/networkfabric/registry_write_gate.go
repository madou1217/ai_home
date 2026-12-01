package networkfabric

import "context"

// registryWriteGate serializes persistent mutations without blocking snapshot
// readers.
type registryWriteGate chan struct{}

func newRegistryWriteGate() registryWriteGate {
	return make(registryWriteGate, 1)
}

// acquire takes ownership of the write gate, waiting for any in-flight
// mutation to finish or for ctx to be cancelled. The returned release function
// must be called exactly once to hand the gate back.
func (g registryWriteGate) acquire(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-g
		return nil, err
	}
	var released bool
	return func() {
		if released {
			return
		}
		released = true
		<-g
	}, nil
}
