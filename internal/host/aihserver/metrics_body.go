package aihserver

import (
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/transport/http/managementmetricsapi"
)

// A reverse proxy may still be reading when its handler returns. Never hold
// the snapshot lock during I/O or drain, buffer or close a caller's body.
type timedRequestBody struct {
	io.ReadCloser
	started                             time.Time
	mu                                  sync.Mutex
	readTime, throughFirst, throughLast time.Duration
	firstData, lastData                 time.Duration
	end                                 string
}

func (b *timedRequestBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.ReadCloser.Read(p)
	now := time.Now()
	b.mu.Lock()
	b.readTime += now.Sub(start)
	if n > 0 {
		b.lastData = now.Sub(b.started)
		b.throughLast = b.readTime
		if b.firstData == 0 {
			b.firstData, b.throughFirst = b.lastData, b.readTime
		}
	}
	if err == io.EOF {
		b.end = "eof"
	} else if err != nil {
		b.end = "error"
	}
	b.mu.Unlock()
	return n, err
}

func (b *timedRequestBody) snapshot(r *http.Request) (int64, *managementmetricsapi.UploadTiming) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.readTime == 0 {
		return 0, nil
	}
	end := b.end
	if end == "" {
		end = "unobserved"
	}
	return ceilMS(b.readTime), &managementmetricsapi.UploadTiming{
		FirstDataMS: ceilMS(b.firstData), LastDataMS: ceilMS(b.lastData),
		FirstWaitMS: ceilMS(b.throughFirst), MoreWaitMS: ceilMS(b.throughLast - b.throughFirst),
		TailWaitMS: ceilMS(b.readTime - b.throughLast), End: end,
		DeclaredSize: declaredBodySize(r.ContentLength), HTTPMajor: r.ProtoMajor,
		Chunked:   slices.Contains(r.TransferEncoding, "chunked"),
		Forwarded: r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Aih-Proxy-Hops") != "",
	}
}

// Keep only fixed buckets, not exact request sizes, payloads or header values.
func declaredBodySize(size int64) string {
	switch {
	case size < 0:
		return "unknown"
	case size <= 1<<10:
		return "le_1k"
	case size <= 4<<10:
		return "le_4k"
	case size <= 64<<10:
		return "le_64k"
	default:
		return "gt_64k"
	}
}
