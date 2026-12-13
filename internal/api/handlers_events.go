package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
)

// --- Outbound Webhooks (Human-Only Repo Admin) ---

func (s *Router) allowPrivateWebhookTargets() bool {
	if s.events != nil && s.events.Dispatcher() != nil {
		return s.events.Dispatcher().AllowPrivateTargetsForTest
	}
	return false
}

func (s *Router) handleListOutboundWebhooks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can inspect webhooks")
		return
	}
	if s.webhookStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "outbound webhook store is not available")
		return
	}
	activeOnly := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("active_only")), "true")
	hooks, err := s.webhookStore.ListOutboundWebhooksByRepo(ctx, repo.ID, activeOnly)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(hooks, ""))
}

type createOutboundWebhookRequest struct {
	URL      string   `json:"url"`
	Secret   string   `json:"secret"`
	Events   []string `json:"events"`
	IsActive *bool    `json:"is_active"`
}

func (s *Router) handleCreateOutboundWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can create webhooks")
		return
	}
	if s.webhookStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "outbound webhook store is not available")
		return
	}
	var req createOutboundWebhookRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	targetURL := strings.TrimSpace(req.URL)
	if err := events.ValidateWebhookURL(ctx, targetURL, s.allowPrivateWebhookTargets()); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	evList := cleanEventList(req.Events)
	if len(evList) == 0 {
		evList = []string{"*"}
	}
	isActive := true
	if req.IsActive != nil {
		isActive = *req.IsActive
	}

	now := domain.FormatUTC(s.nowFn())
	wh := &domain.OutboundWebhook{
		WebhookID:       domain.MustNewID(),
		RepoID:          repo.ID,
		URL:             targetURL,
		Secret:          req.Secret,
		Events:          evList,
		IsActive:        isActive,
		CreatedByUserID: act.User.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.webhookStore.CreateOutboundWebhook(ctx, wh); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  &act.User.ID,
		EventType:    "webhook.created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "outbound_webhook",
		ResourceID:   &wh.WebhookID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"url": wh.URL, "events": wh.Events}),
		CreatedAt:    now,
	})
	writeJSON(w, http.StatusCreated, wh)
}

type patchOutboundWebhookRequest struct {
	URL      *string  `json:"url"`
	Secret   *string  `json:"secret"`
	Events   []string `json:"events"`
	IsActive *bool    `json:"is_active"`
}

func (s *Router) handlePatchOutboundWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can update webhooks")
		return
	}
	if s.webhookStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "outbound webhook store is not available")
		return
	}
	webhookID := strings.TrimSpace(chi.URLParam(r, "webhook_id"))
	wh, err := s.webhookStore.GetOutboundWebhookByID(ctx, webhookID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if wh.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "webhook not found in repository")
		return
	}

	var req patchOutboundWebhookRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.URL != nil {
		u := strings.TrimSpace(*req.URL)
		if err := events.ValidateWebhookURL(ctx, u, s.allowPrivateWebhookTargets()); err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		wh.URL = u
	}
	if req.Secret != nil {
		wh.Secret = *req.Secret
	}
	if req.Events != nil {
		evList := cleanEventList(req.Events)
		if len(evList) == 0 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "events list cannot be empty")
			return
		}
		wh.Events = evList
	}
	if req.IsActive != nil {
		wh.IsActive = *req.IsActive
	}
	wh.UpdatedAt = domain.FormatUTC(s.nowFn())
	if err := s.webhookStore.UpdateOutboundWebhook(ctx, wh); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, wh)
}

func (s *Router) handleDeleteOutboundWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can delete webhooks")
		return
	}
	if s.webhookStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "outbound webhook store is not available")
		return
	}
	webhookID := strings.TrimSpace(chi.URLParam(r, "webhook_id"))
	wh, err := s.webhookStore.GetOutboundWebhookByID(ctx, webhookID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if wh.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "webhook not found in repository")
		return
	}
	if err := s.webhookStore.DeleteOutboundWebhook(ctx, wh.WebhookID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":    true,
		"webhook_id": wh.WebhookID,
	})
}

func (s *Router) handleListWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can inspect webhook deliveries")
		return
	}
	if s.webhookStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "outbound webhook store is not available")
		return
	}
	webhookID := strings.TrimSpace(chi.URLParam(r, "webhook_id"))
	wh, err := s.webhookStore.GetOutboundWebhookByID(ctx, webhookID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if wh.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "webhook not found in repository")
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid limit parameter")
			return
		}
		if n > maxPageLimit {
			n = maxPageLimit
		}
		limit = n
	}
	deliveries, err := s.webhookStore.ListWebhookDeliveries(ctx, wh.WebhookID, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(deliveries, ""))
}

func (s *Router) handleRedeliverWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can redeliver webhooks")
		return
	}
	if s.webhookStore == nil || s.events == nil || s.events.Dispatcher() == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "webhook dispatcher is not configured")
		return
	}
	webhookID := strings.TrimSpace(chi.URLParam(r, "webhook_id"))
	deliveryID := strings.TrimSpace(chi.URLParam(r, "delivery_id"))
	wh, err := s.webhookStore.GetOutboundWebhookByID(ctx, webhookID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if wh.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "webhook not found in repository")
		return
	}
	orig, err := s.webhookStore.GetWebhookDeliveryByID(ctx, deliveryID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if orig.WebhookID != wh.WebhookID || orig.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "webhook delivery not found")
		return
	}

	redelivered, err := s.events.Dispatcher().Redeliver(ctx, orig.DeliveryID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, redelivered)
}

func cleanEventList(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, ev := range in {
		trimmed := strings.TrimSpace(ev)
		if trimmed == "" {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	return out
}

// --- User Inbox Notifications ---

func (s *Router) handleListNotifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if s.notifStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "notification store is not available")
		return
	}
	unreadOnly := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("unread_only")), "true")
	cursor := strings.TrimSpace(r.URL.Query().Get("cursor"))
	limit := 50
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid limit parameter")
			return
		}
		if n > maxPageLimit {
			n = maxPageLimit
		}
		limit = n
	}

	items, nextCursor, err := s.notifStore.ListNotificationsByUser(ctx, act.User.ID, unreadOnly, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	unreadCount, err := s.notifStore.CountUnreadNotifications(ctx, act.User.ID)
	if err != nil {
		unreadCount = 0
	}
	page := newPageResponse(items, nextCursor)
	writeJSON(w, http.StatusOK, map[string]any{
		"items":        page.Items,
		"next_cursor":  page.NextCursor,
		"unread_count": unreadCount,
	})
}

func (s *Router) handleMarkNotificationRead(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if s.notifStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "notification store is not available")
		return
	}
	notifID := strings.TrimSpace(chi.URLParam(r, "notification_id"))
	now := domain.FormatUTC(s.nowFn())
	if err := s.notifStore.MarkNotificationRead(ctx, notifID, act.User.ID, now); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"read":            true,
		"notification_id": notifID,
		"read_at":         now,
	})
}

func (s *Router) handleMarkAllNotificationsRead(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	if s.notifStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "notification store is not available")
		return
	}
	now := domain.FormatUTC(s.nowFn())
	updated, err := s.notifStore.MarkAllNotificationsRead(ctx, act.User.ID, now)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"updated": updated,
		"read_at": now,
	})
}

// --- Real-Time SSE Event Stream (/api/v1/events/stream) ---

func (s *Router) handleEventsStream(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human session or PAT required")
		return
	}
	if s.events == nil || s.events.Broker() == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "event stream broker is not configured")
		return
	}

	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	if repoID != "" {
		repo, err := s.store.GetRepositoryByID(ctx, repoID)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if err := auth.AuthorizeRepoAccess(ctx, s.repoAccess, act.Principal(), repo, domain.RepoPermissionRead); err != nil {
			mapAndWriteError(w, r, err)
			return
		}
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "streaming unsupported by response writer")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	s.metrics.IncSSEActive()
	defer s.metrics.DecSSEActive()

	evCh, unsub := s.events.Broker().Subscribe(act.User.ID, repoID)
	defer unsub()

	_, _ = fmt.Fprintf(w, ": connected %s\n\n", domain.FormatUTC(s.nowFn()))
	flusher.Flush()

	heartbeatInterval := s.sseHeartbeat
	if heartbeatInterval <= 0 {
		heartbeatInterval = 20 * time.Second
	}
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, _ = fmt.Fprintf(w, ": heartbeat %s\n\n", domain.FormatUTC(s.nowFn()))
			flusher.Flush()
		case ev, open := <-evCh:
			if !open {
				return
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if ev.ID != "" {
				_, _ = fmt.Fprintf(w, "id: %s\n", ev.ID)
			}
			if ev.Type != "" {
				_, _ = fmt.Fprintf(w, "event: %s\n", ev.Type)
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}
}
