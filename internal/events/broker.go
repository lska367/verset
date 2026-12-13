// Package events provides real-time SSE pub/sub event streaming, SSRF-hardened
// outbound webhook delivery with HMAC-SHA256 signing and retries, and unified
// user inbox notifications.
package events

import (
	"maps"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/lska367/verset/internal/domain"
)

// Canonical Verset event types emitted across HITL, VCS, verification, and release flows.
const (
	EventIntentPlanPending        = "intent.plan_pending"
	EventIntentPlanApproved       = "intent.plan_approved"
	EventIntentPlanRevised        = "intent.plan_revised"
	EventIntentPlanAbandoned      = "intent.plan_abandoned"
	EventStackCreated             = "stack.created"
	EventStackSubmitted           = "stack.submitted"
	EventStackMerged              = "stack.merged"
	EventStackClosed              = "stack.closed"
	EventStackReopened            = "stack.reopened"
	EventStackRebased             = "stack.rebased"
	EventStackBestOfNSelected     = "stack.best_of_n_selected"
	EventReviewSubmitted          = "review.submitted"
	EventCommentCreated           = "comment.created"
	EventCommentSuggestionApplied = "comment.suggestion_applied"
	EventVerificationCompleted    = "verification.completed"
	EventTaintTriggered           = "taint.triggered"
	EventReleasePublished         = "release.published"

	// EventNotificationCreated is an internal per-user SSE notification fan-out event
	// delivered only to the targeted recipient user's SSE stream.
	EventNotificationCreated = "notification.created"
)

// SupportedWebhookEvents lists the canonical repository event types available for
// outbound webhook subscriptions.
var SupportedWebhookEvents = []string{
	EventIntentPlanPending,
	EventIntentPlanApproved,
	EventIntentPlanRevised,
	EventIntentPlanAbandoned,
	EventStackCreated,
	EventStackSubmitted,
	EventStackMerged,
	EventStackClosed,
	EventStackReopened,
	EventStackRebased,
	EventStackBestOfNSelected,
	EventReviewSubmitted,
	EventCommentCreated,
	EventCommentSuggestionApplied,
	EventVerificationCompleted,
	EventTaintTriggered,
	EventReleasePublished,
}

// Event is a structured real-time domain event streamed over SSE and routed to
// outbound webhooks and user notifications.
type Event struct {
	ID        string         `json:"id"`
	Type      string         `json:"type"`
	RepoID    string         `json:"repo_id,omitempty"`
	UserID    string         `json:"user_id,omitempty"`
	Timestamp string         `json:"timestamp"`
	Payload   map[string]any `json:"payload,omitempty"`
}

const defaultSubscriberBuffer = 64

type subscriber struct {
	id     uint64
	userID string
	repoID string
	ch     chan Event
}

func (s *subscriber) matches(ev Event) bool {
	// Wildcard subscriber receives all events.
	if s.userID == "" && s.repoID == "" {
		return true
	}

	// Private per-user inbox notification events only match the targeted recipient.
	if ev.Type == EventNotificationCreated {
		if s.userID == "" || ev.UserID != s.userID {
			return false
		}
		if s.repoID != "" && ev.RepoID != s.repoID {
			return false
		}
		return true
	}

	// Repository-scoped subscription receives all non-private events for that repo.
	if s.repoID != "" {
		return ev.RepoID == s.repoID
	}

	// User-only subscription receives events explicitly addressed to this user.
	return ev.UserID != "" && ev.UserID == s.userID
}

// Broker is a thread-safe in-process SSE pub/sub broker using non-blocking
// buffered delivery so slow consumers drop events cleanly rather than stalling
// publishers or other subscribers.
type Broker struct {
	bufSize int

	mu      sync.RWMutex
	closed  bool
	nextID  uint64
	subs    map[uint64]*subscriber
	dropped atomic.Int64
}

// NewBroker constructs a Broker with an optional per-subscriber channel buffer size
// (defaulting to 64 when omitted or <= 0).
func NewBroker(bufferSize ...int) *Broker {
	buf := defaultSubscriberBuffer
	if len(bufferSize) > 0 && bufferSize[0] > 0 {
		buf = bufferSize[0]
	}
	return &Broker{
		bufSize: buf,
		subs:    make(map[uint64]*subscriber),
	}
}

// Subscribe registers a listener scoped by optional userID and repoID and returns
// its read-only event channel alongside an idempotent unsubscribe function.
//
// Filtering rules:
//   - userID == "" && repoID == "": wildcard, receives all events.
//   - repoID != "": receives all repository events matching repoID (plus userID's
//     own notification.created events for that repo when userID != "").
//   - userID != "" && repoID == "": receives events targeted to userID (including
//     notification.created inbox updates) without leaking unrelated repositories.
func (b *Broker) Subscribe(userID string, repoID string) (<-chan Event, func()) {
	if b == nil {
		ch := make(chan Event)
		close(ch)
		return ch, func() {}
	}

	userID = strings.TrimSpace(userID)
	repoID = strings.TrimSpace(repoID)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		ch := make(chan Event)
		close(ch)
		return ch, func() {}
	}
	b.nextID++
	id := b.nextID
	sub := &subscriber{
		id:     id,
		userID: userID,
		repoID: repoID,
		ch:     make(chan Event, b.bufSize),
	}
	b.subs[id] = sub
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			if existing, ok := b.subs[id]; ok {
				delete(b.subs, id)
				close(existing.ch)
			}
			b.mu.Unlock()
		})
	}
	return sub.ch, unsubscribe
}

// Publish broadcasts ev to all matching subscribers using non-blocking sends.
// If a subscriber's buffer is full, the event is dropped for that slow consumer
// without blocking the publisher or affecting other subscribers.
func (b *Broker) Publish(ev Event) {
	if b == nil {
		return
	}
	if strings.TrimSpace(ev.ID) == "" {
		ev.ID = domain.MustNewID()
	}
	if strings.TrimSpace(ev.Timestamp) == "" {
		ev.Timestamp = domain.NowUTC()
	}
	if ev.Payload != nil {
		ev.Payload = maps.Clone(ev.Payload)
	}

	b.mu.RLock()
	defer b.mu.RUnlock()
	if b.closed {
		return
	}
	for _, sub := range b.subs {
		if !sub.matches(ev) {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			b.dropped.Add(1)
		}
	}
}

// SubscriberCount returns the number of currently active subscribers.
func (b *Broker) SubscriberCount() int {
	if b == nil {
		return 0
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// DroppedCount returns the cumulative number of events dropped due to full
// subscriber buffers.
func (b *Broker) DroppedCount() int64 {
	if b == nil {
		return 0
	}
	return b.dropped.Load()
}

// Close disconnects and closes all active subscribers. Subsequent Subscribe calls
// return a closed channel and Publish becomes a no-op.
func (b *Broker) Close() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for id, sub := range b.subs {
		delete(b.subs, id)
		close(sub.ch)
	}
}
