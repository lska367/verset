package events

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const defaultAsyncDispatchTimeout = 30 * time.Second

// ServiceOption configures an events.Service instance.
type ServiceOption func(*Service)

// WithSyncDispatch forces Emit to dispatch outbound webhooks synchronously instead
// of spawning a background goroutine (useful for deterministic unit tests).
func WithSyncDispatch(syncDispatch bool) ServiceOption {
	return func(s *Service) {
		s.SyncDispatch = syncDispatch
	}
}

// WithServiceClock overrides the clock used by events.Service.
func WithServiceClock(fn func() time.Time) ServiceOption {
	return func(s *Service) {
		if fn != nil {
			s.clock = fn
		}
	}
}

// Service coordinates persistent user inbox notifications, live SSE event streaming,
// and outbound repository webhook dispatch.
type Service struct {
	// SyncDispatch dispatches outbound webhooks synchronously inside Emit when true.
	SyncDispatch bool

	notifStore domain.NotificationStore
	broker     *Broker
	dispatcher *Dispatcher
	clock      func() time.Time
	wg         sync.WaitGroup
}

// NewService constructs a unified events.Service combining optional
// domain.NotificationStore, *Broker, and *Dispatcher dependencies.
func NewService(
	notifStore domain.NotificationStore,
	broker *Broker,
	dispatcher *Dispatcher,
	opts ...ServiceOption,
) *Service {
	s := &Service{
		notifStore: notifStore,
		broker:     broker,
		dispatcher: dispatcher,
		clock:      func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Broker returns the underlying SSE Broker (may be nil).
func (s *Service) Broker() *Broker {
	if s == nil {
		return nil
	}
	return s.broker
}

// Dispatcher returns the underlying outbound webhook Dispatcher (may be nil).
func (s *Service) Dispatcher() *Dispatcher {
	if s == nil {
		return nil
	}
	return s.dispatcher
}

// Wait blocks until all in-flight asynchronous webhook dispatches spawned by Emit finish.
func (s *Service) Wait() {
	if s == nil {
		return
	}
	s.wg.Wait()
}

// Emit persists deduplicated user notifications, publishes the live event (plus
// per-recipient notification updates) to the SSE broker, and triggers matching
// outbound repository webhooks asynchronously (or synchronously when SyncDispatch is true).
func (s *Service) Emit(
	ctx context.Context,
	ev Event,
	notifyUserIDs []string,
	title, body, targetType, targetID string,
) error {
	if s == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if strings.TrimSpace(ev.ID) == "" {
		ev.ID = domain.MustNewID()
	}
	if strings.TrimSpace(ev.Timestamp) == "" {
		ev.Timestamp = domain.FormatUTC(s.clock())
	}
	if ev.Payload != nil {
		ev.Payload = maps.Clone(ev.Payload)
	}

	uniqueRecipients := dedupeNonEmptyStrings(notifyUserIDs)
	effectiveTitle := strings.TrimSpace(title)
	if effectiveTitle == "" {
		effectiveTitle = ev.Type
	}
	var repoIDPtr *string
	if trimmedRepo := strings.TrimSpace(ev.RepoID); trimmedRepo != "" {
		repoIDPtr = &trimmedRepo
	}

	// 1. Insert domain.Notification rows for each unique recipient user.
	createdNotifs := make([]domain.Notification, 0, len(uniqueRecipients))
	var notifErrs []error
	if s.notifStore != nil && len(uniqueRecipients) > 0 {
		for _, uid := range uniqueRecipients {
			n := domain.Notification{
				NotificationID: domain.MustNewID(),
				UserID:         uid,
				RepoID:         repoIDPtr,
				Kind:           ev.Type,
				Title:          effectiveTitle,
				Body:           body,
				TargetType:     targetType,
				TargetID:       targetID,
				IsRead:         false,
				CreatedAt:      ev.Timestamp,
			}
			if err := s.notifStore.CreateNotification(ctx, &n); err != nil {
				notifErrs = append(notifErrs, err)
				continue
			}
			createdNotifs = append(createdNotifs, n)
		}
	}

	// 2. Publish live Event to the SSE Broker (plus per-user inbox notification events).
	if s.broker != nil {
		s.broker.Publish(ev)

		if ev.Type != EventNotificationCreated && len(uniqueRecipients) > 0 {
			notifByUser := make(map[string]domain.Notification, len(createdNotifs))
			for _, n := range createdNotifs {
				notifByUser[n.UserID] = n
			}
			for _, uid := range uniqueRecipients {
				notifPayload := map[string]any{
					"kind":        ev.Type,
					"title":       effectiveTitle,
					"body":        body,
					"target_type": targetType,
					"target_id":   targetID,
					"event_id":    ev.ID,
				}
				if n, ok := notifByUser[uid]; ok {
					notifPayload["notification_id"] = n.NotificationID
				}
				s.broker.Publish(Event{
					ID:        domain.MustNewID(),
					Type:      EventNotificationCreated,
					RepoID:    ev.RepoID,
					UserID:    uid,
					Timestamp: ev.Timestamp,
					Payload:   notifPayload,
				})
			}
		}
	}

	// 3. Dispatch to matching outbound webhooks (async by default, sync when SyncDispatch is true).
	if s.dispatcher != nil && repoIDPtr != nil && ev.Type != "" && ev.Type != EventNotificationCreated {
		webhookEnvelope := map[string]any{
			"id":        ev.ID,
			"type":      ev.Type,
			"repo_id":   *repoIDPtr,
			"timestamp": ev.Timestamp,
			"payload":   ev.Payload,
		}
		if s.SyncDispatch {
			_, _ = s.dispatcher.Dispatch(ctx, *repoIDPtr, ev.Type, webhookEnvelope)
		} else {
			baseCtx := context.WithoutCancel(ctx)
			repoID := *repoIDPtr
			evType := ev.Type
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				dispatchCtx, cancel := context.WithTimeout(baseCtx, defaultAsyncDispatchTimeout)
				defer cancel()
				_, _ = s.dispatcher.Dispatch(dispatchCtx, repoID, evType, webhookEnvelope)
			}()
		}
	}

	return errors.Join(notifErrs...)
}

func dedupeNonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
