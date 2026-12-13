package api

import (
	"encoding/csv"
	"net/http"
	"strings"

	"github.com/lska367/verset/internal/domain"
)

func (s *Router) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !s.canAdministerRepo(ctx, act, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can inspect audit events")
		return
	}

	filter, format, err := parseAuditQueryFilter(r, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var (
		eventsList []domain.AuditEvent
		nextCursor string
	)
	if s.globalAudit != nil {
		eventsList, nextCursor, err = s.globalAudit.ListGlobalAuditEvents(ctx, filter)
	} else {
		eventsList, nextCursor, err = s.store.ListAuditEventsByRepo(ctx, repo.ID, filter.Cursor, filter.Limit)
	}
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	if format == "csv" {
		writeAuditEventsCSV(w, eventsList, "repo-audit-events.csv")
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(eventsList, nextCursor))
}

func (s *Router) handleListGlobalAuditEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.globalAudit == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "global audit store is not available")
		return
	}
	repoID := strings.TrimSpace(r.URL.Query().Get("repo_id"))
	filter, format, err := parseAuditQueryFilter(r, repoID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	eventsList, nextCursor, err := s.globalAudit.ListGlobalAuditEvents(ctx, filter)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if format == "csv" {
		writeAuditEventsCSV(w, eventsList, "global-audit-events.csv")
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(eventsList, nextCursor))
}

func parseAuditQueryFilter(r *http.Request, repoID string) (domain.AuditEventFilter, string, error) {
	cursor, limit, err := parsePagination(r)
	if err != nil {
		return domain.AuditEventFilter{}, "", err
	}
	q := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	if format == "" {
		format = "json"
	}
	if format != "json" && format != "csv" {
		return domain.AuditEventFilter{}, "", domain.ErrInvalidInput
	}
	filter := domain.AuditEventFilter{
		RepoID:       repoID,
		ActorUserID:  strings.TrimSpace(q.Get("actor_user_id")),
		ActorAgentID: strings.TrimSpace(q.Get("actor_agent_id")),
		EventType:    strings.TrimSpace(q.Get("event_type")),
		Severity:     domain.AuditSeverity(strings.TrimSpace(q.Get("severity"))),
		Outcome:      domain.AuditOutcome(strings.TrimSpace(q.Get("outcome"))),
		ResourceType: strings.TrimSpace(q.Get("resource_type")),
		ResourceID:   strings.TrimSpace(q.Get("resource_id")),
		Since:        strings.TrimSpace(q.Get("since")),
		Until:        strings.TrimSpace(q.Get("until")),
		Cursor:       cursor,
		Limit:        limit,
	}
	return filter, format, nil
}

func writeAuditEventsCSV(w http.ResponseWriter, eventsList []domain.AuditEvent, filename string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"id",
		"created_at",
		"repo_id",
		"actor_user_id",
		"actor_agent_id",
		"capability_token_id",
		"event_type",
		"severity",
		"resource_type",
		"resource_id",
		"outcome",
		"client_ip",
		"request_id",
		"metadata_json",
	})
	for _, ev := range eventsList {
		_ = cw.Write([]string{
			ev.ID,
			ev.CreatedAt,
			derefStr(ev.RepoID),
			derefStr(ev.ActorUserID),
			derefStr(ev.ActorAgentID),
			derefStr(ev.CapabilityTokenID),
			ev.EventType,
			string(ev.Severity),
			ev.ResourceType,
			derefStr(ev.ResourceID),
			string(ev.Outcome),
			derefStr(ev.ClientIP),
			derefStr(ev.RequestID),
			ev.MetadataJSON,
		})
	}
	cw.Flush()
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
