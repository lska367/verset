package api

import (
	"net/http"
)

func (s *Router) handleListAuditEvents(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if !canAdministerRepo(act.User, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", "only repository owner or admin can inspect audit events")
		return
	}

	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	events, nextCursor, err := s.store.ListAuditEventsByRepo(ctx, repo.ID, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(events, nextCursor))
}
