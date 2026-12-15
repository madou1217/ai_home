package webuiprojectsapi

// Bound extra concurrent DB reads even during a burst of catalog refreshes.
// When saturated, keep the ordinary synchronous provider path.
var indexSlots = make(chan struct{}, 4)

type indexRead[T any] struct {
	done      chan struct{}
	value     T
	truncated bool
	failure   any
	load      func(*scanner) T
}

func startIndexRead[T any](parent *scanner, load func(*scanner) T) *indexRead[T] {
	select {
	case indexSlots <- struct{}{}:
	default:
		return &indexRead[T]{load: load}
	}
	// No mutable scanner state is shared with the main directory walk.
	worker := newScanner(parent.ctx, parent.hostHome, parent.aiHome, 0)
	read := &indexRead[T]{done: make(chan struct{})}
	go func() {
		defer func() {
			// Hand the panic back to the caller's existing recovery boundary.
			// A failed index read must not authorize legacy rollout discovery.
			read.failure = recover()
			read.truncated = worker.truncated || worker.ctx.Err() != nil
			<-indexSlots
			close(read.done)
		}()
		read.value = load(worker)
	}()
	return read
}

func (read *indexRead[T]) wait() {
	if read.done != nil {
		<-read.done
	}
}

func (read *indexRead[T]) take(parent *scanner) T {
	if read.load != nil {
		return read.load(parent)
	}
	read.wait()
	if read.failure != nil {
		panic(read.failure)
	}
	if read.truncated {
		parent.truncated = true
	}
	return read.value
}
