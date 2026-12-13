package events_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/store/sqlite"
)

type eventsHarness struct {
	t     *testing.T
	ctx   context.Context
	store *sqlite.Store
	alice *domain.User
	bob   *domain.User
	repo  *domain.Repository
}

func newEventsHarness(t *testing.T) *eventsHarness {
	t.Helper()
	ctx := context.Background()
	cfg := config.DefaultConfig()
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.SQLiteBusyTimeoutMS = 5000

	st, err := sqlite.Open(ctx, cfg)
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(ctx); err != nil {
		t.Fatalf("store.Migrate: %v", err)
	}

	now := domain.NowUTC()
	alice := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "alice",
		Email:             "alice@verset.local",
		DisplayName:       "Alice",
		Role:              domain.UserRoleAdmin,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	bob := &domain.User{
		ID:                domain.MustNewID(),
		Username:          "bob",
		Email:             "bob@verset.local",
		DisplayName:       "Bob",
		Role:              domain.UserRoleMember,
		IsActive:          true,
		SSHPublicKeysJSON: "[]",
		CreatedAt:         now,
		UpdatedAt:         now,
	}
	for _, u := range []*domain.User{alice, bob} {
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatalf("CreateUser(%s): %v", u.Username, err)
		}
	}

	repoID := domain.MustNewID()
	repo := &domain.Repository{
		ID:               repoID,
		OwnerID:          alice.ID,
		OwnerSlug:        alice.Username,
		Name:             "events-demo",
		Description:      "events test repo",
		Visibility:       domain.VisibilityPrivate,
		DefaultBranch:    "main",
		StorageRelPath:   "repos/" + repoID,
		PolicyJSON:       "{}",
		MirrorAuthKind:   domain.MirrorAuthNone,
		MirrorLastStatus: domain.MirrorSyncNever,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := st.CreateRepository(ctx, repo); err != nil {
		t.Fatalf("CreateRepository: %v", err)
	}

	return &eventsHarness{
		t:     t,
		ctx:   ctx,
		store: st,
		alice: alice,
		bob:   bob,
		repo:  repo,
	}
}

func TestBrokerPubSubFilteringSlowConsumerAndConcurrency(t *testing.T) {
	b := events.NewBroker(2)
	defer b.Close()

	wildCh, wildUnsub := b.Subscribe("", "")
	defer wildUnsub()

	repo1Ch, repo1Unsub := b.Subscribe("", "repo-1")
	defer repo1Unsub()

	aliceRepo1Ch, aliceRepo1Unsub := b.Subscribe("alice", "repo-1")
	defer aliceRepo1Unsub()

	aliceUserCh, aliceUserUnsub := b.Subscribe("alice", "")
	defer aliceUserUnsub()

	bobUserCh, bobUserUnsub := b.Subscribe("bob", "")
	defer bobUserUnsub()

	slowCh, slowUnsub := b.Subscribe("", "repo-1")
	defer slowUnsub()

	if got := b.SubscriberCount(); got != 6 {
		t.Fatalf("SubscriberCount = %d, want 6", got)
	}

	// Publish repo-1 event; wildcard, repo1, aliceRepo1, and slowCh should receive it;
	// user-only subscribers should NOT receive unrelated unaddressed repo events.
	b.Publish(events.Event{
		Type:    events.EventStackMerged,
		RepoID:  "repo-1",
		Payload: map[string]any{"stack_id": "stk-1"},
	})

	for name, ch := range map[string]<-chan events.Event{
		"wild":       wildCh,
		"repo1":      repo1Ch,
		"aliceRepo1": aliceRepo1Ch,
	} {
		select {
		case ev := <-ch:
			if ev.Type != events.EventStackMerged || ev.RepoID != "repo-1" {
				t.Fatalf("%s got unexpected event: %+v", name, ev)
			}
			if !domain.ValidateUUIDv7(ev.ID) {
				t.Fatalf("%s expected auto-filled UUIDv7 event ID, got %q", name, ev.ID)
			}
			if ev.Timestamp == "" {
				t.Fatalf("%s expected auto-filled timestamp", name)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s timed out waiting for event", name)
		}
	}

	// Ensure user-only channels did not receive unaddressed repo event.
	for name, ch := range map[string]<-chan events.Event{
		"aliceUser": aliceUserCh,
		"bobUser":   bobUserCh,
	} {
		select {
		case ev := <-ch:
			t.Fatalf("%s should not have received unaddressed repo event, got %+v", name, ev)
		default:
		}
	}

	// Publish private notification for alice: aliceRepo1, aliceUser, wild get it;
	// repo1 (unauthenticated/no user) and bobUser must NOT receive it.
	b.Publish(events.Event{
		Type:    events.EventNotificationCreated,
		RepoID:  "repo-1",
		UserID:  "alice",
		Payload: map[string]any{"title": "hello alice"},
	})

	for name, ch := range map[string]<-chan events.Event{
		"wild":       wildCh,
		"aliceRepo1": aliceRepo1Ch,
		"aliceUser":  aliceUserCh,
	} {
		select {
		case ev := <-ch:
			if ev.Type != events.EventNotificationCreated || ev.UserID != "alice" {
				t.Fatalf("%s got unexpected notif event: %+v", name, ev)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s timed out waiting for notification event", name)
		}
	}
	for name, ch := range map[string]<-chan events.Event{
		"repo1":   repo1Ch,
		"bobUser": bobUserCh,
	} {
		select {
		case ev := <-ch:
			t.Fatalf("%s leaked private alice notification: %+v", name, ev)
		default:
		}
	}

	// Slow consumer test: slowCh has buffer 2 (1 item already queued). Publish 5 more events
	// without draining slowCh; Publish MUST NOT block, and DroppedCount must increment!
	for i := 0; i < 5; i++ {
		b.Publish(events.Event{
			Type:   events.EventCommentCreated,
			RepoID: "repo-1",
		})
	}
	if b.DroppedCount() == 0 {
		t.Fatalf("expected non-zero DroppedCount for slow consumer")
	}
	// Drain slowCh to verify it still has buffered events and didn't deadlock.
	if len(slowCh) != 2 {
		t.Fatalf("expected slowCh buffer full at 2, got %d", len(slowCh))
	}

	// Idempotent unsubscribe + concurrent publishers under -race.
	slowUnsub()
	slowUnsub() // must not panic
	if got := b.SubscriberCount(); got != 5 {
		t.Fatalf("SubscriberCount after unsub = %d, want 5", got)
	}

	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ch, unsub := b.Subscribe("user-"+strconv.Itoa(idx), "repo-1")
			defer unsub()
			for i := 0; i < 20; i++ {
				b.Publish(events.Event{Type: events.EventStackRebased, RepoID: "repo-1"})
				select {
				case <-ch:
				default:
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestWebhookDispatcherHMACSigningRetriesRedeliverAndSSRF(t *testing.T) {
	h := newEventsHarness(t)

	// 1. SSRF protection blocks loopback, private RFC1918, link-local metadata, IPv6 loopback, and localhost.
	ssrfTargets := []string{
		"http://127.0.0.1:8080/hook",
		"http://localhost:9000/hook",
		"http://10.0.0.5/hook",
		"http://172.16.0.1/hook",
		"http://192.168.1.10/hook",
		"http://169.254.169.254/latest/meta-data/",
		"http://[::1]:8080/hook",
		"http://[::ffff:127.0.0.1]:8080/hook",
		"http://100.64.0.1/hook",
		"http://0.0.0.0/hook",
		"http://metadata.google.internal/computeMetadata/v1/",
	}
	for _, target := range ssrfTargets {
		if err := events.ValidateWebhookURL(h.ctx, target, false); !errors.Is(err, events.ErrSSRFBlocked) {
			t.Fatalf("ValidateWebhookURL(%q, false) = %v, want ErrSSRFBlocked", target, err)
		}
	}

	// Real httptest server on loopback: verify Dispatcher blocks it by default (AllowPrivateTargetsForTest=false)!
	var blockedHits atomic.Int32
	blockedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blockedHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer blockedSrv.Close()

	now := domain.NowUTC()
	ssrfHook := &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             blockedSrv.URL,
		Secret:          "secret-1",
		Events:          []string{"stack.merged"},
		IsActive:        true,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := h.store.CreateOutboundWebhook(h.ctx, ssrfHook); err != nil {
		t.Fatalf("CreateOutboundWebhook: %v", err)
	}

	strictDispatcher := events.NewDispatcher(h.store, events.WithRetryBackoff(5*time.Millisecond))
	deliveries, err := strictDispatcher.Dispatch(h.ctx, h.repo.ID, events.EventStackMerged, map[string]any{"stack_id": "stk-ssrf"})
	if !errors.Is(err, events.ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked from strict dispatcher, got %v", err)
	}
	if blockedHits.Load() != 0 {
		t.Fatalf("expected 0 hits on blocked loopback server, got %d", blockedHits.Load())
	}
	if len(deliveries) != 1 || deliveries[0].DeliveredAt != nil || !strings.Contains(deliveries[0].ErrorMessage, "SSRF") {
		t.Fatalf("expected persisted failed SSRF delivery record, got %+v", deliveries)
	}

	// Clean up SSRF hook before testing valid deliveries with AllowPrivateTargetsForTest=true.
	if err := h.store.DeleteOutboundWebhook(h.ctx, ssrfHook.WebhookID); err != nil {
		t.Fatal(err)
	}

	// 2. Test HMAC-SHA256 signing, headers, wildcard subscription, and 5xx retries (fail twice, succeed on 3rd).
	type capturedReq struct {
		Event         string
		DeliveryID    string
		TimestampRFC  string
		TimestampUnix string
		Signature     string
		Body          []byte
	}
	var (
		mu       sync.Mutex
		captured []capturedReq
		attempts atomic.Int32
	)
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n := attempts.Add(1)
		mu.Lock()
		captured = append(captured, capturedReq{
			Event:         r.Header.Get("X-Verset-Event"),
			DeliveryID:    r.Header.Get("X-Verset-Delivery"),
			TimestampRFC:  r.Header.Get("X-Verset-Timestamp"),
			TimestampUnix: r.Header.Get("X-Verset-Timestamp-Unix"),
			Signature:     r.Header.Get("X-Verset-Signature-256"),
			Body:          body,
		})
		mu.Unlock()
		if n <= 2 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream error"))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer flakySrv.Close()

	// Inactive hook and unrelated-event hook should NOT be triggered.
	var untouchedHits atomic.Int32
	untouchedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		untouchedHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer untouchedSrv.Close()

	secret := "whsec_super_secret_key"
	wildHook := &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             flakySrv.URL,
		Secret:          secret,
		Events:          []string{"*"},
		IsActive:        true,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	inactiveHook := &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             untouchedSrv.URL,
		Secret:          "x",
		Events:          []string{"*"},
		IsActive:        false,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	otherEventHook := &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             untouchedSrv.URL,
		Secret:          "x",
		Events:          []string{"release.published"},
		IsActive:        true,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	for _, wh := range []*domain.OutboundWebhook{wildHook, inactiveHook, otherEventHook} {
		if err := h.store.CreateOutboundWebhook(h.ctx, wh); err != nil {
			t.Fatal(err)
		}
	}

	fixedTime := time.Date(2026, 7, 28, 12, 0, 0, 0, time.UTC)
	dispatcher := events.NewDispatcher(
		h.store,
		events.WithRetryBackoff(5*time.Millisecond),
		events.WithClock(func() time.Time { return fixedTime }),
	)
	dispatcher.AllowPrivateTargetsForTest = true

	deliveries, err = dispatcher.Dispatch(h.ctx, h.repo.ID, events.EventReviewSubmitted, map[string]any{
		"change_id": "chg-123",
		"decision":  "approved",
	})
	if err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if untouchedHits.Load() != 0 {
		t.Fatalf("expected inactive/unrelated hooks untouched, got %d hits", untouchedHits.Load())
	}
	if len(deliveries) != 1 {
		t.Fatalf("expected 1 delivery, got %d", len(deliveries))
	}
	del := deliveries[0]
	if del.StatusCode != http.StatusAccepted || del.AttemptCount != 3 || del.DeliveredAt == nil || del.ErrorMessage != "" {
		t.Fatalf("unexpected delivery state after retries: %+v", del)
	}
	if !domain.ValidateUUIDv7(del.DeliveryID) {
		t.Fatalf("expected UUIDv7 delivery ID, got %q", del.DeliveryID)
	}

	mu.Lock()
	if len(captured) != 3 {
		t.Fatalf("expected 3 HTTP attempts, got %d", len(captured))
	}
	lastReq := captured[2]
	mu.Unlock()

	if lastReq.Event != events.EventReviewSubmitted {
		t.Fatalf("X-Verset-Event = %q, want %q", lastReq.Event, events.EventReviewSubmitted)
	}
	if lastReq.DeliveryID != del.DeliveryID {
		t.Fatalf("X-Verset-Delivery = %q, want %q", lastReq.DeliveryID, del.DeliveryID)
	}
	if lastReq.TimestampRFC != fixedTime.Format(time.RFC3339) {
		t.Fatalf("X-Verset-Timestamp = %q, want %q", lastReq.TimestampRFC, fixedTime.Format(time.RFC3339))
	}
	wantUnix := strconv.FormatInt(fixedTime.Unix(), 10)
	if lastReq.TimestampUnix != wantUnix {
		t.Fatalf("X-Verset-Timestamp-Unix = %q, want %q", lastReq.TimestampUnix, wantUnix)
	}
	if !events.VerifyWebhookSignature(secret, lastReq.TimestampUnix, lastReq.Body, lastReq.Signature) {
		t.Fatalf("HMAC signature verification failed: sig=%q", lastReq.Signature)
	}
	if events.VerifyWebhookSignature("wrong-secret", lastReq.TimestampUnix, lastReq.Body, lastReq.Signature) {
		t.Fatalf("HMAC signature unexpectedly verified with wrong secret")
	}

	// Verify persisted delivery in SQLite.
	storedDel, err := h.store.GetWebhookDeliveryByID(h.ctx, del.DeliveryID)
	if err != nil {
		t.Fatalf("GetWebhookDeliveryByID: %v", err)
	}
	if storedDel.AttemptCount != 3 || storedDel.StatusCode != http.StatusAccepted || storedDel.ResponseBody != `{"ok":true}` {
		t.Fatalf("unexpected stored delivery: %+v", storedDel)
	}

	// 3. Test Redeliver replays the original payload under a brand-new delivery UUIDv7.
	replayed, err := dispatcher.Redeliver(h.ctx, del.DeliveryID)
	if err != nil {
		t.Fatalf("Redeliver failed: %v", err)
	}
	if replayed.DeliveryID == del.DeliveryID || !domain.ValidateUUIDv7(replayed.DeliveryID) {
		t.Fatalf("expected new UUIDv7 delivery_id on replay, got %q (orig %q)", replayed.DeliveryID, del.DeliveryID)
	}
	if replayed.StatusCode != http.StatusAccepted || replayed.AttemptCount != 1 || replayed.DeliveredAt == nil {
		t.Fatalf("unexpected replayed delivery: %+v", replayed)
	}
	if replayed.PayloadJSON != storedDel.PayloadJSON {
		t.Fatalf("replayed payload mismatch: got %q want %q", replayed.PayloadJSON, storedDel.PayloadJSON)
	}

	// Verify 4xx does NOT retry.
	var badReqHits atomic.Int32
	badReqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badReqHits.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("invalid payload"))
	}))
	defer badReqSrv.Close()

	badHook := &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             badReqSrv.URL,
		Secret:          secret,
		Events:          []string{"taint.triggered"},
		IsActive:        true,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := h.store.CreateOutboundWebhook(h.ctx, badHook); err != nil {
		t.Fatal(err)
	}
	badDels, badErr := dispatcher.Dispatch(h.ctx, h.repo.ID, events.EventTaintTriggered, map[string]any{"reason": "untrusted"})
	if badErr == nil {
		t.Fatalf("expected error on 400 webhook response")
	}
	if badReqHits.Load() != 1 {
		t.Fatalf("expected 400 response not to retry (1 attempt), got %d", badReqHits.Load())
	}
	if len(badDels) != 2 { // wildHook ("*") + badHook
		t.Fatalf("expected 2 deliveries (wild + bad), got %d", len(badDels))
	}
}

func TestNotificationServiceEmitEndToEnd(t *testing.T) {
	h := newEventsHarness(t)

	var webhookBody []byte
	var webhookEvent string
	var webhookHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webhookHits.Add(1)
		webhookEvent = r.Header.Get("X-Verset-Event")
		webhookBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := domain.NowUTC()
	if err := h.store.CreateOutboundWebhook(h.ctx, &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          h.repo.ID,
		URL:             srv.URL,
		Secret:          "s3cr3t",
		Events:          []string{events.EventIntentPlanPending},
		IsActive:        true,
		CreatedByUserID: h.alice.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatal(err)
	}

	broker := events.NewBroker(16)
	defer broker.Close()

	dispatcher := events.NewDispatcher(h.store, events.WithAllowPrivateTargetsForTest(true))
	svc := events.NewService(h.store, broker, dispatcher, events.WithSyncDispatch(true))

	repoCh, unsubRepo := broker.Subscribe("", h.repo.ID)
	defer unsubRepo()
	aliceCh, unsubAlice := broker.Subscribe(h.alice.ID, "")
	defer unsubAlice()
	bobCh, unsubBob := broker.Subscribe(h.bob.ID, "")
	defer unsubBob()

	// Emit with duplicate recipients and blanks -> must deduplicate cleanly.
	err := svc.Emit(
		h.ctx,
		events.Event{
			Type:   events.EventIntentPlanPending,
			RepoID: h.repo.ID,
			Payload: map[string]any{
				"intent_id":    "int-1",
				"plan_version": 1,
			},
		},
		[]string{h.alice.ID, h.alice.ID, " ", h.bob.ID},
		"Plan v1 awaiting approval",
		"Agent proposed a new plan.",
		"intent",
		"int-1",
	)
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}

	// 1. Check persisted deduplicated notifications in SQLite.
	aliceNotifs, _, err := h.store.ListNotificationsByUser(h.ctx, h.alice.ID, false, "", 10)
	if err != nil || len(aliceNotifs) != 1 {
		t.Fatalf("expected 1 deduplicated notification for alice, got %d err=%v", len(aliceNotifs), err)
	}
	if aliceNotifs[0].Kind != events.EventIntentPlanPending || aliceNotifs[0].Title != "Plan v1 awaiting approval" || aliceNotifs[0].TargetID != "int-1" {
		t.Fatalf("unexpected alice notification: %+v", aliceNotifs[0])
	}
	bobNotifs, _, err := h.store.ListNotificationsByUser(h.ctx, h.bob.ID, false, "", 10)
	if err != nil || len(bobNotifs) != 1 {
		t.Fatalf("expected 1 notification for bob, got %d err=%v", len(bobNotifs), err)
	}

	// 2. Check SSE broker deliveries: repoCh got intent.plan_pending; aliceCh & bobCh got notification.created.
	select {
	case ev := <-repoCh:
		if ev.Type != events.EventIntentPlanPending || ev.RepoID != h.repo.ID {
			t.Fatalf("repoCh unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("repoCh timed out")
	}
	for name, ch := range map[string]<-chan events.Event{"alice": aliceCh, "bob": bobCh} {
		select {
		case ev := <-ch:
			if ev.Type != events.EventNotificationCreated {
				t.Fatalf("%s expected notification.created, got %+v", name, ev)
			}
			if ev.Payload["kind"] != events.EventIntentPlanPending {
				t.Fatalf("%s unexpected payload: %+v", name, ev.Payload)
			}
		case <-time.After(time.Second):
			t.Fatalf("%s timed out waiting for SSE notification", name)
		}
	}

	// 3. Check webhook dispatched synchronously with envelope JSON.
	if webhookHits.Load() != 1 || webhookEvent != events.EventIntentPlanPending {
		t.Fatalf("expected 1 webhook delivery for intent.plan_pending, hits=%d event=%q", webhookHits.Load(), webhookEvent)
	}
	var env map[string]any
	if err := json.Unmarshal(webhookBody, &env); err != nil {
		t.Fatalf("unmarshal webhook body: %v", err)
	}
	if env["type"] != events.EventIntentPlanPending || env["repo_id"] != h.repo.ID {
		t.Fatalf("unexpected webhook envelope: %+v", env)
	}

	// 4. Test async dispatch + Wait().
	svc.SyncDispatch = false
	if err := svc.Emit(
		h.ctx,
		events.Event{Type: events.EventIntentPlanPending, RepoID: h.repo.ID},
		nil,
		"",
		"",
		"intent",
		"int-2",
	); err != nil {
		t.Fatalf("async Emit failed: %v", err)
	}
	svc.Wait()
	if webhookHits.Load() != 2 {
		t.Fatalf("expected 2 webhook deliveries after async Emit + Wait, got %d", webhookHits.Load())
	}
}
