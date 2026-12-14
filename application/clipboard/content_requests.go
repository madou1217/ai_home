package clipboard

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ContentRequestTTL bounds automatic work caused by one explicit user action.
const ContentRequestTTL = 2 * time.Hour

var ErrContentRequestInactive = errors.New("clipboard_content_request_inactive")

// ContentRequest identifies one user request across sync passes and restarts.
type ContentRequest struct {
	SHA256        string `json:"sha256"`
	RequestedAtMs int64  `json:"requestedAtMs"`
}

type contentRequestReader interface {
	ContentRequestDetails(context.Context, string, int) ([]ContentRequest, error)
}

func (s *Service) ContentRequestDetails(ctx context.Context, sha string, limit int) ([]ContentRequest, error) {
	if store, ok := s.store.(contentRequestReader); ok {
		return store.ContentRequestDetails(ctx, sha, limit)
	}
	shas, err := s.store.ListContentRequests(ctx, limit)
	requests := make([]ContentRequest, 0, len(shas))
	for _, value := range shas {
		if sha == "" || value == sha {
			requests = append(requests, ContentRequest{SHA256: value})
		}
	}
	return requests, err
}

type contentRequestStatusReader interface {
	ContentRequestStatus(context.Context, string) ([]ContentRequest, bool, error)
}

// PollContentRequests returns pending transfers and, only for a single hash,
// whether the receiver already holds a durable copy of that item.
func (s *Service) PollContentRequests(ctx context.Context, sha string, limit int) ([]ContentRequest, bool, error) {
	sha = strings.ToLower(strings.TrimSpace(sha))
	if sha != "" {
		if reader, ok := s.store.(contentRequestStatusReader); ok {
			return reader.ContentRequestStatus(ctx, sha)
		}
	}
	requests, err := s.ContentRequestDetails(ctx, sha, limit)
	if err != nil || sha == "" {
		return requests, false, err
	}
	item, found, err := s.GetBySHA(ctx, sha)
	return requests, found && item.Materialized, err
}

func (s *Service) HasContentRequest(ctx context.Context, sha string) (bool, error) {
	requests, err := s.ContentRequestDetails(ctx, strings.ToLower(strings.TrimSpace(sha)), 200)
	return len(requests) > 0, err
}

// EnsureMaterialization is used by content polling. It must never revive a
// cancelled, expired, or exhausted request. Only an explicit POST may retry.
func (s *Service) EnsureMaterialization(ctx context.Context, id string) (Item, bool, error) {
	item, found, err := s.store.GetItemByID(ctx, strings.TrimSpace(id))
	if err != nil {
		return Item{}, false, err
	}
	if !found {
		return Item{}, false, ErrNotFound
	}
	if item.Materialized {
		return item, true, nil
	}
	if item.Kind != KindFile {
		return s.RequestMaterialization(ctx, id)
	}
	active, err := s.HasContentRequest(ctx, item.SHA256)
	if err != nil {
		return Item{}, false, err
	}
	if !active {
		return item, false, ErrContentRequestInactive
	}
	return item, false, nil
}

func (s *Service) CancelMaterialization(ctx context.Context, id string) error {
	item, found, err := s.store.GetItemByID(ctx, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	if err := s.store.ClearContentRequest(ctx, item.SHA256); err != nil {
		return err
	}
	s.notifyChanged()
	return nil
}
