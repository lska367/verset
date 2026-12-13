package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/verify"
)

const inlineTrajectoryLimitBytes = 16 * 1024 // >16 KB trajectories offload to BlobStore

type createAgentRunHTTPRequest struct {
	ID              *string `json:"id"`
	IntentID        *string `json:"intent_id"`
	StackID         *string `json:"stack_id"`
	ChangeID        *string `json:"change_id"`
	JJChangeID      *string `json:"jj_change_id"`
	AgentIdentityID *string `json:"agent_identity_id"`
	OTelTraceID     *string `json:"otel_trace_id"`
	OTelRootSpanID  *string `json:"otel_root_span_id"`

	GenAIProvider      string  `json:"gen_ai_provider"`
	GenAIRequestModel  string  `json:"gen_ai_request_model"`
	GenAIResponseModel *string `json:"gen_ai_response_model"`
	InputTokens        int64   `json:"input_tokens"`
	OutputTokens       int64   `json:"output_tokens"`
	CacheReadTokens    int64   `json:"cache_read_tokens"`
	CostUSD            float64 `json:"cost_usd"`

	GenAI *struct {
		ProviderName  string  `json:"provider_name"`
		RequestModel  string  `json:"request_model"`
		ResponseModel *string `json:"response_model"`
		Usage         struct {
			InputTokens          int64  `json:"input_tokens"`
			OutputTokens         int64  `json:"output_tokens"`
			CacheReadInputTokens *int64 `json:"cache_read_input_tokens"`
		} `json:"usage"`
		CostUSDMicros *int64   `json:"cost_usd_micros"`
		CostUSD       *float64 `json:"cost_usd"`
	} `json:"gen_ai"`

	Status             domain.AgentRunStatus   `json:"status"`
	DurationMS         int64                   `json:"duration_ms"`
	PromptDigestSHA256 *string                 `json:"prompt_digest_sha256"`
	TrajectoryFormat   domain.TrajectoryFormat `json:"trajectory_format"`
	TrajectoryPayload  string                  `json:"trajectory_payload"`
	OTelSpansJSON      *string                 `json:"otel_spans_json"`
	AgentTrace         any                     `json:"agent_trace"`
	AgentTraceJSON     string                  `json:"agent_trace_json"`
	SummaryText        string                  `json:"summary_text"`
	TranscriptSummary  *string                 `json:"transcript_summary"`
	ErrorMessage       *string                 `json:"error_message"`
	StartedAt          *string                 `json:"started_at"`
	EndedAt            *string                 `json:"ended_at"`
}

func (s *Router) handleCreateAgentRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)

	var req createAgentRunHTTPRequest
	if err := decodeJSON(w, r, &req, maxTelemetryBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	provider := strings.TrimSpace(req.GenAIProvider)
	reqModel := strings.TrimSpace(req.GenAIRequestModel)
	respModel := strPtrOpt(req.GenAIResponseModel)
	inTok, outTok, cacheTok, costUSD := req.InputTokens, req.OutputTokens, req.CacheReadTokens, req.CostUSD
	if req.GenAI != nil {
		if provider == "" {
			provider = strings.TrimSpace(req.GenAI.ProviderName)
		}
		if reqModel == "" {
			reqModel = strings.TrimSpace(req.GenAI.RequestModel)
		}
		if respModel == nil {
			respModel = strPtrOpt(req.GenAI.ResponseModel)
		}
		if inTok == 0 {
			inTok = req.GenAI.Usage.InputTokens
		}
		if outTok == 0 {
			outTok = req.GenAI.Usage.OutputTokens
		}
		if cacheTok == 0 && req.GenAI.Usage.CacheReadInputTokens != nil {
			cacheTok = *req.GenAI.Usage.CacheReadInputTokens
		}
		if costUSD == 0 {
			if req.GenAI.CostUSD != nil {
				costUSD = *req.GenAI.CostUSD
			} else if req.GenAI.CostUSDMicros != nil {
				costUSD = float64(*req.GenAI.CostUSDMicros) / 1_000_000.0
			}
		}
	}
	if provider == "" {
		provider = "unknown"
	}
	if reqModel == "" {
		reqModel = "unknown"
	}

	var changeIDPtr, stackIDPtr, intentIDPtr *string
	stackIDPtr = strPtrOpt(req.StackID)
	intentIDPtr = strPtrOpt(req.IntentID)
	if act.IsAgent && act.Claims != nil && intentIDPtr == nil {
		intentIDPtr = act.Claims.IntentID
	}

	if req.ChangeID != nil && strings.TrimSpace(*req.ChangeID) != "" {
		ch, err := s.store.GetChangeByID(ctx, strings.TrimSpace(*req.ChangeID))
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		if ch.RepoID != repo.ID {
			writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "change not found in repository")
			return
		}
		changeIDPtr = &ch.ID
		if stackIDPtr == nil {
			stackIDPtr = &ch.StackID
		}
	} else if req.JJChangeID != nil && strings.TrimSpace(*req.JJChangeID) != "" {
		ch, err := s.store.GetChangeByJJID(ctx, repo.ID, strings.TrimSpace(*req.JJChangeID))
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		changeIDPtr = &ch.ID
		if stackIDPtr == nil {
			stackIDPtr = &ch.StackID
		}
	}

	var agentID, operatorID string
	var tokenIDPtr *string
	if act.IsAgent && act.Claims != nil {
		operatorID = act.Claims.OperatorID
		agentID = act.Claims.AgentIdentityID
		tokenIDPtr = strPtrIfNonEmpty(act.Claims.TokenID)
		targetIntent := ""
		if intentIDPtr != nil {
			targetIntent = *intentIDPtr
		}
		if err := s.tokens.AuthorizeToolOrAction(ctx, act.Claims, auth.ActionAuthRequest{
			Action:           auth.ActionReportTelemetry,
			RequiredScope:    domain.ScopeWriteTelemetry,
			TargetRepoID:     repo.ID,
			TargetIntentID:   targetIntent,
			InputTokenDelta:  inTok,
			OutputTokenDelta: outTok,
			CostUSDDelta:     costUSD,
			ClientIP:         clientIP(r),
			RequestID:        auth.RequestIDFromContext(ctx),
		}); err != nil {
			mapAndWriteError(w, r, err)
			return
		}
	} else if act.User != nil {
		operatorID = act.User.ID
		if req.AgentIdentityID != nil && strings.TrimSpace(*req.AgentIdentityID) != "" {
			agentID = strings.TrimSpace(*req.AgentIdentityID)
		} else {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "agent_identity_id is required when reporting via human credential")
			return
		}
	}

	runStatus := req.Status
	if runStatus == "" {
		runStatus = domain.AgentRunCompleted
	}
	if !runStatus.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid agent_run status")
		return
	}

	agentTraceJSON := strings.TrimSpace(req.AgentTraceJSON)
	if agentTraceJSON == "" && req.AgentTrace != nil {
		agentTraceJSON = mustMarshalJSONObject(req.AgentTrace)
	}
	if agentTraceJSON == "" {
		agentTraceJSON = "{}"
	}

	summaryText := strings.TrimSpace(req.SummaryText)
	if summaryText == "" && req.TranscriptSummary != nil {
		summaryText = strings.TrimSpace(*req.TranscriptSummary)
	}

	trajPayload := req.TrajectoryPayload
	trajFmt := req.TrajectoryFormat
	if trajPayload == "" && req.OTelSpansJSON != nil {
		trajPayload = *req.OTelSpansJSON
		if trajFmt == "" {
			trajFmt = domain.TrajectoryOTelGenAIJSONL
		}
	}
	if trajFmt == "" {
		if req.AgentTrace != nil {
			trajFmt = domain.TrajectoryAgentTraceJSON
		} else {
			trajFmt = domain.TrajectoryRawText
		}
	}
	if !trajFmt.Valid() {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid trajectory_format")
		return
	}

	var trajBlobSHA *string
	var trajBytes int64
	if len(trajPayload) > inlineTrajectoryLimitBytes && s.blobs != nil {
		sha, sz, err := s.blobs.PutBlob(ctx, strings.NewReader(trajPayload))
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		trajBlobSHA = &sha
		trajBytes = sz
		s.recordRepoBlob(repo.ID, sha)
		if summaryText == "" {
			summaryText = "trajectory offloaded to blob sha256:" + sha
		}
	} else if trajPayload != "" {
		trajBytes = int64(len(trajPayload))
		if summaryText == "" {
			summaryText = trajPayload
		}
	}

	runID := domain.MustNewID()
	if req.ID != nil && domain.ValidateUUIDv7(*req.ID) {
		runID = *req.ID
	}
	now := domain.FormatUTC(s.nowFn())
	startedAt := now
	if req.StartedAt != nil && strings.TrimSpace(*req.StartedAt) != "" {
		startedAt = strings.TrimSpace(*req.StartedAt)
	}
	endedAt := req.EndedAt
	if endedAt == nil && (runStatus == domain.AgentRunCompleted || runStatus == domain.AgentRunFailed || runStatus == domain.AgentRunAborted) {
		endedAt = &now
	}

	run := &domain.AgentRun{
		ID:                   runID,
		RepoID:               repo.ID,
		IntentID:             intentIDPtr,
		StackID:              stackIDPtr,
		ChangeID:             changeIDPtr,
		OperatorID:           operatorID,
		AgentIdentityID:      agentID,
		CapabilityTokenID:    tokenIDPtr,
		OTelTraceID:          strPtrOpt(req.OTelTraceID),
		OTelRootSpanID:       strPtrOpt(req.OTelRootSpanID),
		GenAIProvider:        provider,
		GenAIRequestModel:    reqModel,
		GenAIResponseModel:   respModel,
		Status:               runStatus,
		InputTokens:          inTok,
		OutputTokens:         outTok,
		CacheReadTokens:      cacheTok,
		CostUSD:              costUSD,
		DurationMS:           req.DurationMS,
		PromptDigestSHA256:   strPtrOpt(req.PromptDigestSHA256),
		TrajectoryFormat:     trajFmt,
		TrajectoryBlobSHA256: trajBlobSHA,
		TrajectorySizeBytes:  trajBytes,
		AgentTraceJSON:       agentTraceJSON,
		SummaryText:          summaryText,
		ErrorMessage:         strPtrOpt(req.ErrorMessage),
		StartedAt:            startedAt,
		EndedAt:              strPtrOpt(endedAt),
		CreatedAt:            now,
		UpdatedAt:            now,
	}

	if err := s.store.CreateAgentRun(ctx, run); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, run)
}

type otlpAnyValue struct {
	StringValue *string  `json:"stringValue"`
	IntValue    any      `json:"intValue"`
	DoubleValue *float64 `json:"doubleValue"`
	BoolValue   *bool    `json:"boolValue"`
}

type otlpKeyValue struct {
	Key   string       `json:"key"`
	Value otlpAnyValue `json:"value"`
}

type otlpExportTraceRequest struct {
	ResourceSpans []struct {
		Resource struct {
			Attributes []otlpKeyValue `json:"attributes"`
		} `json:"resource"`
		ScopeSpans []struct {
			Spans []struct {
				TraceID           string         `json:"traceId"`
				SpanID            string         `json:"spanId"`
				ParentSpanID      string         `json:"parentSpanId"`
				Name              string         `json:"name"`
				StartTimeUnixNano any            `json:"startTimeUnixNano"`
				EndTimeUnixNano   any            `json:"endTimeUnixNano"`
				Attributes        []otlpKeyValue `json:"attributes"`
				Status            struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				} `json:"status"`
			} `json:"spans"`
		} `json:"scopeSpans"`
	} `json:"resourceSpans"`
}

func (s *Router) handleOTLPTraces(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	act, _ := actorFromContext(ctx)

	r.Body = http.MaxBytesReader(w, r.Body, maxTelemetryBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "failed to read OTLP trace payload")
		return
	}
	var otlpReq otlpExportTraceRequest
	if err := json.Unmarshal(rawBody, &otlpReq); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "malformed OTLP JSON payload")
		return
	}

	var sharedBlobSHA *string
	var sharedBlobBytes int64
	if len(rawBody) > inlineTrajectoryLimitBytes && s.blobs != nil {
		sha, sz, putErr := s.blobs.PutBlob(ctx, strings.NewReader(string(rawBody)))
		if putErr != nil {
			mapAndWriteError(w, r, putErr)
			return
		}
		sharedBlobSHA = &sha
		sharedBlobBytes = sz
	}

	ingestedIDs := make([]string, 0)
	now := domain.FormatUTC(s.nowFn())

	for _, rs := range otlpReq.ResourceSpans {
		resAttrs := otlpAttrsToMap(rs.Resource.Attributes)
		for _, ss := range rs.ScopeSpans {
			for _, sp := range ss.Spans {
				attrs := otlpAttrsToMap(sp.Attributes)
				merged := mergeStringMaps(resAttrs, attrs)

				provider := firstNonEmpty(attrString(merged, "gen_ai.provider.name"), attrString(merged, "gen_ai.system"))
				reqModel := attrString(merged, "gen_ai.request.model")
				// Only bridge spans that carry GenAI or explicit verset attributes.
				if provider == "" && reqModel == "" && attrString(merged, "verset.repo_id") == "" && attrString(merged, "verset.repo_slug") == "" {
					continue
				}
				if provider == "" {
					provider = "unknown"
				}
				if reqModel == "" {
					reqModel = "unknown"
				}

				repoID, repoErr := s.resolveOTLPRepoID(ctx, act, merged)
				if repoErr != nil {
					mapAndWriteError(w, r, repoErr)
					return
				}

				inTok := firstNonZeroInt64(attrInt64(merged, "gen_ai.usage.input_tokens"), attrInt64(merged, "gen_ai.usage.prompt_tokens"))
				outTok := firstNonZeroInt64(attrInt64(merged, "gen_ai.usage.output_tokens"), attrInt64(merged, "gen_ai.usage.completion_tokens"))
				cacheTok := attrInt64(merged, "gen_ai.usage.cache_read.input_tokens")
				costUSD := attrFloat64(merged, "verset.cost_usd")
				intentIDPtr := strPtrIfNonEmpty(attrString(merged, "verset.intent_id"))

				var operatorID, agentID string
				var tokenIDPtr *string
				if act.IsAgent && act.Claims != nil {
					operatorID = act.Claims.OperatorID
					agentID = act.Claims.AgentIdentityID
					tokenIDPtr = strPtrIfNonEmpty(act.Claims.TokenID)
					if intentIDPtr == nil {
						intentIDPtr = act.Claims.IntentID
					}
					targetIntent := ""
					if intentIDPtr != nil {
						targetIntent = *intentIDPtr
					}
					if authErr := s.tokens.AuthorizeToolOrAction(ctx, act.Claims, auth.ActionAuthRequest{
						Action:           auth.ActionReportTelemetry,
						RequiredScope:    domain.ScopeWriteTelemetry,
						TargetRepoID:     repoID,
						TargetIntentID:   targetIntent,
						InputTokenDelta:  inTok,
						OutputTokenDelta: outTok,
						CostUSDDelta:     costUSD,
						ClientIP:         clientIP(r),
						RequestID:        auth.RequestIDFromContext(ctx),
					}); authErr != nil {
						mapAndWriteError(w, r, authErr)
						return
					}
				} else if act.User != nil {
					operatorID = act.User.ID
					agentID = attrString(merged, "verset.agent_identity_id")
					if agentID == "" {
						writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "verset.agent_identity_id span attribute is required for human OTLP ingestion")
						return
					}
				}

				var changeIDPtr, stackIDPtr *string
				if cid := attrString(merged, "verset.change_id"); cid != "" {
					if ch, cErr := s.store.GetChangeByID(ctx, cid); cErr == nil && ch.RepoID == repoID {
						changeIDPtr = &ch.ID
						stackIDPtr = &ch.StackID
					}
				} else if jjID := attrString(merged, "verset.jj_change_id"); jjID != "" {
					if ch, cErr := s.store.GetChangeByJJID(ctx, repoID, jjID); cErr == nil {
						changeIDPtr = &ch.ID
						stackIDPtr = &ch.StackID
					}
				}

				startNS := anyToInt64(sp.StartTimeUnixNano)
				endNS := anyToInt64(sp.EndTimeUnixNano)
				var durationMS int64
				startedAt := now
				var endedAt *string
				if startNS > 0 {
					startedAt = domain.FormatUTC(time.Unix(0, startNS).UTC())
				}
				if endNS > 0 {
					e := domain.FormatUTC(time.Unix(0, endNS).UTC())
					endedAt = &e
					if startNS > 0 && endNS >= startNS {
						durationMS = (endNS - startNS) / int64(time.Millisecond)
					}
				}

				runStatus := domain.AgentRunCompleted
				var errMsg *string
				if sp.Status.Code == 2 { // OTLP STATUS_CODE_ERROR
					runStatus = domain.AgentRunFailed
					errMsg = strPtrIfNonEmpty(sp.Status.Message)
				}

				trajBytes := int64(len(rawBody))
				if sharedBlobSHA != nil {
					trajBytes = sharedBlobBytes
					s.recordRepoBlob(repoID, *sharedBlobSHA)
				}
				respModel := strPtrIfNonEmpty(attrString(merged, "gen_ai.response.model"))
				summary := attrString(merged, "verset.summary_text")
				if summary == "" {
					summary = strings.TrimSpace(sp.Name)
				}

				run := &domain.AgentRun{
					ID:                   domain.MustNewID(),
					RepoID:               repoID,
					IntentID:             intentIDPtr,
					StackID:              stackIDPtr,
					ChangeID:             changeIDPtr,
					OperatorID:           operatorID,
					AgentIdentityID:      agentID,
					CapabilityTokenID:    tokenIDPtr,
					OTelTraceID:          strPtrIfNonEmpty(sp.TraceID),
					OTelRootSpanID:       strPtrIfNonEmpty(sp.SpanID),
					GenAIProvider:        provider,
					GenAIRequestModel:    reqModel,
					GenAIResponseModel:   respModel,
					Status:               runStatus,
					InputTokens:          inTok,
					OutputTokens:         outTok,
					CacheReadTokens:      cacheTok,
					CostUSD:              costUSD,
					DurationMS:           durationMS,
					TrajectoryFormat:     domain.TrajectoryOTelGenAIJSONL,
					TrajectoryBlobSHA256: sharedBlobSHA,
					TrajectorySizeBytes:  trajBytes,
					AgentTraceJSON:       "{}",
					SummaryText:          summary,
					ErrorMessage:         errMsg,
					StartedAt:            startedAt,
					EndedAt:              endedAt,
					CreatedAt:            now,
					UpdatedAt:            now,
				}
				if err := s.store.CreateAgentRun(ctx, run); err != nil {
					mapAndWriteError(w, r, err)
					return
				}
				ingestedIDs = append(ingestedIDs, run.ID)
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"partialSuccess":   map[string]any{},
		"ingested_count":   len(ingestedIDs),
		"ingested_run_ids": ingestedIDs,
	})
}

func (s *Router) resolveOTLPRepoID(ctx context.Context, act Actor, attrs map[string]any) (string, error) {
	attrRepoID := attrString(attrs, "verset.repo_id")
	attrRepoSlug := strings.TrimSuffix(attrString(attrs, "verset.repo_slug"), ".git")

	// Agent capability tokens (vsc_) are strictly bound to a single repo.
	// Never resolve arbitrary foreign/unknown slugs before enforcing the binding so
	// agents cannot probe private repository existence (always 403 FORBIDDEN_CROSS_REPO).
	if act.IsAgent && act.Claims != nil {
		if attrRepoID != "" && attrRepoID != act.Claims.RepoID {
			return "", fmt.Errorf("%w: token bound to repo %s cannot ingest OTLP spans for repo %s",
				domain.ErrForbidden, act.Claims.RepoID, attrRepoID)
		}
		if attrRepoSlug != "" {
			boundSlug := strings.TrimSuffix(strings.TrimSpace(act.Claims.RepoSlug), ".git")
			if boundSlug == "" {
				boundRepo, err := s.store.GetRepositoryByID(ctx, act.Claims.RepoID)
				if err != nil {
					return "", fmt.Errorf("%w: token bound to repo %s cannot access %s",
						domain.ErrForbidden, act.Claims.RepoID, attrRepoSlug)
				}
				boundSlug = boundRepo.Slug()
			}
			if !strings.EqualFold(attrRepoSlug, boundSlug) {
				return "", fmt.Errorf("%w: token bound to repo %s cannot ingest OTLP spans for repo %s",
					domain.ErrForbidden, act.Claims.RepoID, attrRepoSlug)
			}
		}
		return act.Claims.RepoID, nil
	}

	// Human callers must identify a repository and hold Write permission on it.
	// Return uniform ErrForbidden for non-admins when the slug/ID does not exist or is
	// unauthorized so private repository slugs cannot be probed via OTLP.
	isAdmin := act.User != nil && act.User.Role == domain.UserRoleAdmin
	var (
		repo *domain.Repository
		err  error
	)
	if attrRepoID != "" {
		repo, err = s.store.GetRepositoryByID(ctx, attrRepoID)
	} else if attrRepoSlug != "" {
		parts := strings.Split(attrRepoSlug, "/")
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return "", fmt.Errorf("%w: invalid verset.repo_slug attribute", domain.ErrInvalidInput)
		}
		repo, err = s.store.GetRepositoryBySlug(ctx, parts[0], parts[1])
	} else {
		return "", fmt.Errorf("%w: verset.repo_id or verset.repo_slug attribute is required", domain.ErrInvalidInput)
	}
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) && !isAdmin {
			return "", fmt.Errorf("%w: repository is not accessible for OTLP telemetry ingestion", domain.ErrForbidden)
		}
		return "", err
	}

	if err := auth.AuthorizeRepoAccess(ctx, s.repoAccess, act.Principal(), repo, domain.RepoPermissionWrite); err != nil {
		return "", err
	}
	return repo.ID, nil
}

func (s *Router) handleListRepoAgentRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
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

	var statusFilter domain.AgentRunStatus
	if rawSt := strings.TrimSpace(r.URL.Query().Get("status")); rawSt != "" {
		st := domain.AgentRunStatus(rawSt)
		if !st.Valid() {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid agent run status filter")
			return
		}
		statusFilter = st
	}
	stackFilter := strings.TrimSpace(r.URL.Query().Get("stack_id"))
	intentFilter := strings.TrimSpace(r.URL.Query().Get("intent_id"))

	var (
		runs []domain.AgentRun
		err  error
	)
	if s.platformStore != nil {
		fetchLim := limit
		if statusFilter != "" || stackFilter != "" || intentFilter != "" {
			fetchLim = 200
		}
		runs, err = s.platformStore.ListRepoAgentRuns(ctx, repo.ID, fetchLim)
	} else {
		runs, err = s.listAllRepoAgentRunsFallback(ctx, repo.ID)
	}
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	filtered := make([]domain.AgentRun, 0, len(runs))
	for _, run := range runs {
		if statusFilter != "" && run.Status != statusFilter {
			continue
		}
		if stackFilter != "" && (run.StackID == nil || *run.StackID != stackFilter) {
			continue
		}
		if intentFilter != "" && (run.IntentID == nil || *run.IntentID != intentFilter) {
			continue
		}
		filtered = append(filtered, run)
		if len(filtered) >= limit {
			break
		}
	}
	writeJSON(w, http.StatusOK, newPageResponse(filtered, ""))
}

func (s *Router) listAllRepoAgentRunsFallback(ctx context.Context, repoID string) ([]domain.AgentRun, error) {
	var all []domain.AgentRun
	cursor := ""
	for {
		stacks, next, err := s.store.ListStacksByRepo(ctx, repoID, nil, cursor, maxPageLimit)
		if err != nil {
			return nil, err
		}
		for _, st := range stacks {
			changes, err := s.store.ListChangesByStack(ctx, st.ID)
			if err != nil {
				return nil, err
			}
			for _, ch := range changes {
				runs, err := s.store.ListAgentRunsByChange(ctx, ch.ID)
				if err != nil {
					return nil, err
				}
				all = append(all, runs...)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].StartedAt != all[j].StartedAt {
			return all[i].StartedAt > all[j].StartedAt
		}
		return all[i].ID > all[j].ID
	})
	return all, nil
}

func (s *Router) handleListChangeAgentRuns(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	jjChangeID := strings.TrimSpace(chi.URLParam(r, "jj_change_id"))
	change, err := s.store.GetChangeByJJID(ctx, repo.ID, jjChangeID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	runs, err := s.store.ListAgentRunsByChange(ctx, change.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(runs, ""))
}

type triggerVerificationHTTPRequest struct {
	StackID             string            `json:"stack_id"`
	JJChangeID          string            `json:"jj_change_id"`
	RevisionID          string            `json:"revision_id"`
	IntentID            *string           `json:"intent_id"`
	AgentRunID          *string           `json:"agent_run_id"`
	RunnerKind          verify.RunnerKind `json:"runner_kind"`
	TargetSuite         string            `json:"target_suite"`
	Command             []string          `json:"command"`
	ImageOrModuleRef    string            `json:"image_or_module_ref"`
	EnvVars             map[string]string `json:"env_vars"`
	NetworkMode         verify.NetworkMode `json:"network_mode"`
	EgressAllowlist     []string          `json:"egress_allowlist"`
	CPUCores            float64           `json:"cpu_cores"`
	MemoryMB            int               `json:"memory_mb"`
	TimeoutSeconds      int               `json:"timeout_seconds"`
	Async               bool              `json:"async"`
	AutoRetryFlaky      bool              `json:"auto_retry_flaky"`
	ForceBypassDebounce bool              `json:"force_bypass_debounce"`
	AffectedPathsOnly   bool              `json:"affected_paths_only"`
}

func (s *Router) handleTriggerVerification(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.verify == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "verification orchestrator is not configured")
		return
	}
	act, _ := actorFromContext(ctx)

	var req triggerVerificationHTTPRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	stackID := strings.TrimSpace(req.StackID)
	if stackID == "" && strings.TrimSpace(req.JJChangeID) != "" {
		ch, err := s.store.GetChangeByJJID(ctx, repo.ID, strings.TrimSpace(req.JJChangeID))
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		stackID = ch.StackID
	}

	trigReq := verify.TriggerRequest{
		RepoID:              repo.ID,
		StackID:             stackID,
		JJChangeID:          strings.TrimSpace(req.JJChangeID),
		RevisionID:          strings.TrimSpace(req.RevisionID),
		IntentID:            strPtrOpt(req.IntentID),
		AgentRunID:          strPtrOpt(req.AgentRunID),
		RunnerKind:          req.RunnerKind,
		TargetSuite:         req.TargetSuite,
		Command:             req.Command,
		ImageOrModuleRef:    req.ImageOrModuleRef,
		EnvVars:             req.EnvVars,
		NetworkMode:         req.NetworkMode,
		EgressAllowlist:     req.EgressAllowlist,
		CPUCores:            req.CPUCores,
		MemoryMB:            req.MemoryMB,
		Timeout:             time.Duration(req.TimeoutSeconds) * time.Second,
		Async:               req.Async,
		AutoRetryFlaky:      req.AutoRetryFlaky,
		ForceBypassDebounce: req.ForceBypassDebounce,
		AffectedPathsOnly:   req.AffectedPathsOnly,
		ClientIP:            clientIP(r),
		RequestID:           auth.RequestIDFromContext(ctx),
	}
	if act.IsAgent && act.Claims != nil {
		trigReq.Claims = act.Claims
		trigReq.TriggeredByTokenID = act.Claims.TokenID
		trigReq.TriggeredByAgentID = strPtrIfNonEmpty(act.Claims.AgentIdentityID)
		trigReq.TriggeredByUserID = strPtrIfNonEmpty(act.Claims.OperatorID)
	} else if act.User != nil {
		trigReq.TriggeredByUserID = &act.User.ID
		if act.Claims != nil {
			trigReq.TriggeredByTokenID = act.Claims.TokenID
		}
	}

	res, err := s.verify.Trigger(ctx, trigReq)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var resp payloadWithTriggerMeta
	if res.Bundle != nil {
		resp.BundleResponse = buildVerificationBundleResponse(ctx, s.store, res.Bundle)
	} else if loaded, gErr := s.store.GetVerificationBundleByID(ctx, res.BundleID); gErr == nil && loaded != nil {
		resp.BundleResponse = buildVerificationBundleResponse(ctx, s.store, loaded)
	}
	resp.BundleID = res.BundleID
	resp.CoalescedByDebounce = res.CoalescedByDebounce
	resp.RemainingRuns = res.RemainingRuns

	status := http.StatusOK
	if res.Status == domain.VerificationPending && !res.CoalescedByDebounce {
		status = http.StatusAccepted
	}
	writeJSON(w, status, resp)
}

type ingestArtifactHTTP struct {
	Kind          string `json:"kind"`
	MimeType      string `json:"mime_type"`
	ContentBase64 string `json:"content_base64"`
	ContentText   string `json:"content_text"`
	URI           string `json:"uri"`
}

type ingestBundleHTTPRequest struct {
	BundleID          string                       `json:"bundle_id"`
	CallbackToken     string                       `json:"callback_token"`
	Status            domain.VerificationStatus    `json:"status"`
	EnvironmentDigest string                    `json:"environment_digest"`
	ExitCode          *int                      `json:"exit_code"`
	DurationMS        *int64                    `json:"duration_ms"`
	TestsTotal        int                       `json:"tests_total"`
	TestsPassed       int                       `json:"tests_passed"`
	TestsFailed       int                       `json:"tests_failed"`
	TestsSkipped      int                       `json:"tests_skipped"`
	CoverageDeltaPct  *float64                  `json:"coverage_delta_pct"`
	TestSummary       *verify.TestSummaryPayload `json:"test_summary"`
	CoverageDelta     *verify.CoverageDeltaPayload `json:"coverage_delta"`
	StaticChecks      []verify.StaticCheckResult `json:"static_checks"`
	Flaky             *verify.FlakyReportPayload `json:"flaky"`
	FlakyTestNames    []string                  `json:"flaky_test_names"`
	StdoutText        string                    `json:"stdout_text"`
	StdoutBase64      string                    `json:"stdout_base64"`
	StderrText        string                    `json:"stderr_text"`
	StderrBase64      string                    `json:"stderr_base64"`
	Artifacts         []ingestArtifactHTTP          `json:"artifacts"`
	SARIFJSON         json.RawMessage               `json:"sarif_json"`
	CoberturaXML      string                        `json:"cobertura_xml"`
	Diagnostics       []domain.DiagnosticAnnotation `json:"diagnostics"`
	CoverageReport    *domain.CoverageReport        `json:"coverage_report"`
	ExternalRunURL    *string                       `json:"external_run_url"`
	StartedAt         *string                       `json:"started_at"`
	FinishedAt        *string                       `json:"finished_at"`
}

func (s *Router) handleIngestVerificationBundleByID(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.verify == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "verification orchestrator is not configured")
		return
	}
	pathBundleID := strings.TrimSpace(chi.URLParam(r, "bundle_id"))
	bundle, err := s.store.GetVerificationBundleByID(ctx, pathBundleID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	repo, err := s.store.GetRepositoryByID(ctx, bundle.RepoID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	s.ingestVerificationBundleForRepo(w, r, repo, pathBundleID)
}

func (s *Router) handleIngestVerificationBundle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if s.verify == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "verification orchestrator is not configured")
		return
	}
	owner := strings.TrimSpace(chi.URLParam(r, "owner"))
	repoName := strings.TrimSuffix(strings.TrimSpace(chi.URLParam(r, "repo")), ".git")
	repo, err := s.store.GetRepositoryBySlug(ctx, owner, repoName)
	if err != nil {
		// Still authenticate if a bearer vsc_/vsp_ was presented so cross-repo doesn't probe.
		if hdr := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(hdr, "Bearer vsc_") {
			if _, st, code, det, aErr := s.authenticateRequest(r, "", true, false); aErr != nil {
				writeProblem(w, r, st, code, det)
				return
			}
		}
		mapAndWriteError(w, r, err)
		return
	}
	s.ingestVerificationBundleForRepo(w, r, repo, "")
}

func (s *Router) ingestVerificationBundleForRepo(w http.ResponseWriter, r *http.Request, repo *domain.Repository, pathBundleID string) {
	ctx := r.Context()
	callbackToken := strings.TrimSpace(r.Header.Get("X-Verset-Callback-Token"))
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if callbackToken == "" && strings.HasPrefix(strings.ToLower(authHdr), "bearer ") {
		raw := strings.TrimSpace(authHdr[len("bearer "):])
		if !strings.HasPrefix(raw, "vsc_") && !strings.HasPrefix(raw, "vsp_") {
			callbackToken = raw
		}
	}

	var bearerAuthed bool
	if callbackToken == "" && authHdr != "" || (callbackToken == "" && s.sessions != nil && r.Header.Get("Cookie") != "") {
		act, st, code, detail, aErr := s.authenticateRequest(r, repo.ID, false, false)
		if aErr != nil {
			writeProblem(w, r, st, code, detail)
			return
		}
		if act.IsAgent && act.Claims != nil {
			scope := domain.ScopeWriteTelemetry
			if !act.Claims.HasScope(scope) && act.Claims.HasScope(domain.ScopeExecVerify) {
				scope = domain.ScopeExecVerify
			}
			if aErr := s.tokens.AuthorizeToolOrAction(ctx, act.Claims, auth.ActionAuthRequest{
				Action:        auth.ActionReportTelemetry,
				RequiredScope: scope,
				TargetRepoID:  repo.ID,
				ClientIP:      clientIP(r),
				RequestID:     auth.RequestIDFromContext(ctx),
			}); aErr != nil {
				mapAndWriteError(w, r, aErr)
				return
			}
		} else if act.User != nil {
			if rbacErr := auth.AuthorizeRepoAccess(ctx, s.repoAccess, act.Principal(), repo, domain.RepoPermissionWrite); rbacErr != nil {
				writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", rbacErr.Error())
				return
			}
		}
		bearerAuthed = true
	}

	var req ingestBundleHTTPRequest
	if err := decodeJSON(w, r, &req, maxTelemetryBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.BundleID == "" && pathBundleID != "" {
		req.BundleID = pathBundleID
	} else if pathBundleID != "" && req.BundleID != pathBundleID {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "bundle_id in body does not match URL path")
		return
	}
	if callbackToken == "" && strings.TrimSpace(req.CallbackToken) != "" {
		callbackToken = strings.TrimSpace(req.CallbackToken)
	}
	if !bearerAuthed && callbackToken == "" {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "callback token or bearer credential required")
		return
	}

	existingBundle, err := s.store.GetVerificationBundleByID(ctx, req.BundleID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if existingBundle.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "verification bundle not found in repository")
		return
	}

	stdoutBytes, err := decodeTextOrBase64(req.StdoutBase64, req.StdoutText, "stdout")
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	stderrBytes, err := decodeTextOrBase64(req.StderrBase64, req.StderrText, "stderr")
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	artifacts := make([]verify.IngestArtifactInput, 0, len(req.Artifacts))
	for _, a := range req.Artifacts {
		content, decErr := decodeTextOrBase64(a.ContentBase64, a.ContentText, "artifact")
		if decErr != nil {
			mapAndWriteError(w, r, decErr)
			return
		}
		artifacts = append(artifacts, verify.IngestArtifactInput{
			Kind:     a.Kind,
			MimeType: a.MimeType,
			Content:  content,
			URI:      a.URI,
		})
	}

	tTotal, tPassed, tFailed, tSkipped := req.TestsTotal, req.TestsPassed, req.TestsFailed, req.TestsSkipped
	var failedDetails []verify.FailedTestDetail
	if req.TestSummary != nil {
		tTotal, tPassed, tFailed, tSkipped = req.TestSummary.Total, req.TestSummary.Passed, req.TestSummary.Failed, req.TestSummary.Skipped
		failedDetails = req.TestSummary.FailedTests
	}
	covDelta := req.CoverageDeltaPct
	if covDelta == nil && req.CoverageDelta != nil {
		covDelta = req.CoverageDelta.DeltaPct
	}
	flakyNames := req.FlakyTestNames
	if len(flakyNames) == 0 && req.Flaky != nil {
		flakyNames = req.Flaky.FlakyTestNames
	}

	updated, err := s.verify.IngestResult(ctx, verify.IngestRequest{
		BundleID:          req.BundleID,
		CallbackToken:     callbackToken,
		Status:            req.Status,
		EnvironmentDigest: req.EnvironmentDigest,
		ExitCode:          req.ExitCode,
		DurationMS:        req.DurationMS,
		TestsTotal:        tTotal,
		TestsPassed:       tPassed,
		TestsFailed:       tFailed,
		TestsSkipped:      tSkipped,
		CoverageDeltaPct:  covDelta,
		FailedTests:       failedDetails,
		StaticChecks:      req.StaticChecks,
		FlakyTestNames:    flakyNames,
		Stdout:            stdoutBytes,
		Stderr:            stderrBytes,
		Artifacts:         artifacts,
		SARIFJSON:         req.SARIFJSON,
		CoberturaXML:      req.CoberturaXML,
		Diagnostics:       req.Diagnostics,
		CoverageReport:    req.CoverageReport,
		ExternalRunURL:    strPtrOpt(req.ExternalRunURL),
		StartedAt:         strPtrOpt(req.StartedAt),
		FinishedAt:        strPtrOpt(req.FinishedAt),
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, buildVerificationBundleResponse(ctx, s.store, updated))
}

func (s *Router) handleListVerifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var bundles []domain.VerificationBundle
	if jjChangeID := strings.TrimSpace(r.URL.Query().Get("jj_change_id")); jjChangeID != "" {
		ch, cErr := s.store.GetChangeByJJID(ctx, repo.ID, jjChangeID)
		if cErr != nil {
			mapAndWriteError(w, r, cErr)
			return
		}
		list, lErr := s.store.ListVerificationBundlesByChange(ctx, ch.ID)
		if lErr != nil {
			mapAndWriteError(w, r, lErr)
			return
		}
		bundles = list
	} else if s.platformStore != nil {
		fetchLimit := limit + 1
		if cursor != "" {
			fetchLimit = 200
		}
		list, lErr := s.platformStore.ListRepoVerificationBundles(ctx, repo.ID, fetchLimit)
		if lErr != nil {
			mapAndWriteError(w, r, lErr)
			return
		}
		bundles = list
	} else {
		list, lErr := s.listAllRepoVerificationBundles(ctx, repo.ID)
		if lErr != nil {
			mapAndWriteError(w, r, lErr)
			return
		}
		bundles = list
	}

	sort.Slice(bundles, func(i, j int) bool {
		if bundles[i].CreatedAt != bundles[j].CreatedAt {
			return bundles[i].CreatedAt > bundles[j].CreatedAt
		}
		return bundles[i].ID > bundles[j].ID
	})

	startIdx := 0
	if cursor != "" {
		for idx, b := range bundles {
			if b.ID < cursor {
				startIdx = idx
				break
			}
			if idx == len(bundles)-1 {
				startIdx = len(bundles)
			}
		}
	}
	var nextCursor string
	endIdx := startIdx + limit
	if endIdx < len(bundles) {
		nextCursor = bundles[endIdx-1].ID
	} else {
		endIdx = len(bundles)
	}

	items := make([]BundleResponse, 0, endIdx-startIdx)
	for _, b := range bundles[startIdx:endIdx] {
		bCopy := b
		items = append(items, buildVerificationBundleResponse(ctx, s.store, &bCopy))
	}
	writeJSON(w, http.StatusOK, newPageResponse(items, nextCursor))
}

func (s *Router) handleGetVerificationBundle(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	bundleID := strings.TrimSpace(chi.URLParam(r, "bundle_id"))
	bundle, err := s.store.GetVerificationBundleByID(ctx, bundleID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if bundle.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "verification bundle not found in repository")
		return
	}
	writeJSON(w, http.StatusOK, buildVerificationBundleResponse(ctx, s.store, bundle))
}

func (s *Router) handleGetVerificationAttestation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.blobs == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "blob store is not configured")
		return
	}
	bundleID := strings.TrimSpace(chi.URLParam(r, "bundle_id"))
	bundle, err := s.store.GetVerificationBundleByID(ctx, bundleID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if bundle.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "verification bundle not found in repository")
		return
	}
	if bundle.AttestationBlobSHA256 == nil || strings.TrimSpace(*bundle.AttestationBlobSHA256) == "" {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "verification bundle does not have a cryptographic attestation")
		return
	}

	rc, _, err := s.blobs.OpenBlob(ctx, *bundle.AttestationBlobSHA256)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	defer rc.Close()

	rawEnv, err := io.ReadAll(io.LimitReader(rc, maxTelemetryBodyBytes))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var env verify.DSSEEnvelope
	if err := json.Unmarshal(rawEnv, &env); err != nil {
		writeProblem(w, r, http.StatusInternalServerError, "INTERNAL_ERROR", "stored attestation envelope is malformed")
		return
	}
	var stmt *verify.InTotoStatement
	if payloadBytes, decErr := base64.StdEncoding.DecodeString(env.Payload); decErr == nil {
		var parsed verify.InTotoStatement
		if uErr := json.Unmarshal(payloadBytes, &parsed); uErr == nil {
			stmt = &parsed
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"bundle_id":               bundle.ID,
		"attestation_format":      bundle.AttestationFormat,
		"attestation_blob_sha256": *bundle.AttestationBlobSHA256,
		"envelope":                env,
		"statement":               stmt,
	})
}

type verifyAttestationRequest struct {
	Envelope json.RawMessage `json:"envelope"`
}

func (s *Router) handleVerifyVerificationAttestation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	signer := s.getAttestationSigner()
	if signer == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "attestation signer is not configured")
		return
	}
	bundleID := strings.TrimSpace(chi.URLParam(r, "bundle_id"))
	bundle, err := s.store.GetVerificationBundleByID(ctx, bundleID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if bundle.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "verification bundle not found in repository")
		return
	}

	var req verifyAttestationRequest
	if err := decodeOptionalJSON(w, r, &req, maxTelemetryBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	var rawEnv []byte
	if len(strings.TrimSpace(string(req.Envelope))) > 0 {
		rawEnv = req.Envelope
	} else {
		if s.blobs == nil {
			writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "blob store is not configured")
			return
		}
		if bundle.AttestationBlobSHA256 == nil || strings.TrimSpace(*bundle.AttestationBlobSHA256) == "" {
			writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "verification bundle does not have a cryptographic attestation")
			return
		}
		rc, _, oErr := s.blobs.OpenBlob(ctx, *bundle.AttestationBlobSHA256)
		if oErr != nil {
			mapAndWriteError(w, r, oErr)
			return
		}
		defer rc.Close()
		rawEnv, err = io.ReadAll(io.LimitReader(rc, maxTelemetryBodyBytes))
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
	}

	stmt, vErr := signer.VerifyDSSE(rawEnv)
	if vErr != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
			"valid":      false,
			"bundle_id":  bundle.ID,
			"key_id":     signer.KeyID(),
			"type":       "https://verset.dev/problems/attestation-invalid",
			"title":      http.StatusText(http.StatusUnprocessableEntity),
			"status":     http.StatusUnprocessableEntity,
			"code":       "ATTESTATION_INVALID",
			"detail":     vErr.Error(),
			"request_id": auth.RequestIDFromContext(ctx),
			"timestamp":  domain.FormatUTC(s.nowFn()),
		})
		return
	}

	pubPEM, _ := signer.PublicKeyPEM()
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":                   true,
		"bundle_id":               bundle.ID,
		"attestation_format":      bundle.AttestationFormat,
		"attestation_blob_sha256": bundle.AttestationBlobSHA256,
		"key_id":                  signer.KeyID(),
		"public_key_pem":          string(pubPEM),
		"statement":               stmt,
	})
}

func (s *Router) handleGetBlob(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.blobs == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "blob store is not configured")
		return
	}
	sha256Hex := strings.TrimSpace(chi.URLParam(r, "sha256"))
	if !isValidSHA256Hex(sha256Hex) {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid sha256 digest")
		return
	}

	owned, err := s.repoOwnsBlob(ctx, repo, sha256Hex)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if !owned {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "blob not found in repository")
		return
	}

	rc, sizeBytes, err := s.blobs.OpenBlob(ctx, sha256Hex)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	defer rc.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, immutable, max-age=31536000")
	w.Header().Set("ETag", `"`+sha256Hex+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(sizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (s *Router) listAllRepoVerificationBundles(ctx context.Context, repoID string) ([]domain.VerificationBundle, error) {
	var all []domain.VerificationBundle
	cursor := ""
	for {
		stacks, next, err := s.store.ListStacksByRepo(ctx, repoID, nil, cursor, maxPageLimit)
		if err != nil {
			return nil, err
		}
		for _, st := range stacks {
			changes, err := s.store.ListChangesByStack(ctx, st.ID)
			if err != nil {
				return nil, err
			}
			for _, ch := range changes {
				bundles, err := s.store.ListVerificationBundlesByChange(ctx, ch.ID)
				if err != nil {
					return nil, err
				}
				all = append(all, bundles...)
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	return all, nil
}

func (s *Router) repoOwnsBlob(ctx context.Context, repo *domain.Repository, sha256Hex string) (bool, error) {
	if repo.AgentsMDSHA256 != nil && *repo.AgentsMDSHA256 == sha256Hex {
		return true, nil
	}
	if s.hasRecordedRepoBlob(repo.ID, sha256Hex) {
		return true, nil
	}
	snapshotKinds := []domain.ContextIndexKind{
		domain.ContextIndexTreeSitterRepoMap,
		domain.ContextIndexRepoMemory,
		domain.ContextIndexSCIPGraph,
		domain.ContextIndexZoektShard,
	}
	for _, kind := range snapshotKinds {
		if snap, err := s.store.GetLatestContextSnapshot(ctx, repo.ID, repo.DefaultBranch, kind); err == nil &&
			snap != nil && snap.SnapshotBlobSHA256 != nil && *snap.SnapshotBlobSHA256 == sha256Hex {
			return true, nil
		}
	}

	if s.releaseStore != nil {
		relCursor := ""
		for {
			rels, nextRel, rErr := s.releaseStore.ListReleasesByRepo(ctx, repo.ID, relCursor, maxPageLimit)
			if rErr != nil {
				break
			}
			for _, rel := range rels {
				if rel.AttestationBlobSHA256 == sha256Hex {
					return true, nil
				}
				if assets, aErr := s.releaseStore.ListReleaseAssets(ctx, rel.ReleaseID); aErr == nil {
					for _, a := range assets {
						if a.BlobSHA256 == sha256Hex {
							return true, nil
						}
					}
				}
			}
			if nextRel == "" {
				break
			}
			relCursor = nextRel
		}
	}

	cursor := ""
	for {
		stacks, next, err := s.store.ListStacksByRepo(ctx, repo.ID, nil, cursor, maxPageLimit)
		if err != nil {
			return false, err
		}
		for _, st := range stacks {
			changes, err := s.store.ListChangesByStack(ctx, st.ID)
			if err != nil {
				return false, err
			}
			for _, ch := range changes {
				bundles, err := s.store.ListVerificationBundlesByChange(ctx, ch.ID)
				if err != nil {
					return false, err
				}
				for _, b := range bundles {
					if bundleReferencesBlob(&b, sha256Hex) {
						return true, nil
					}
				}
				runs, err := s.store.ListAgentRunsByChange(ctx, ch.ID)
				if err != nil {
					return false, err
				}
				for _, run := range runs {
					if run.TrajectoryBlobSHA256 != nil && *run.TrajectoryBlobSHA256 == sha256Hex {
						return true, nil
					}
				}
				revs, err := s.store.ListChangeRevisions(ctx, ch.ID)
				if err != nil {
					return false, err
				}
				for _, rev := range revs {
					for _, kind := range snapshotKinds {
						if snap, err := s.store.GetContextSnapshot(ctx, repo.ID, rev.TreeSHA, kind); err == nil &&
							snap != nil && snap.SnapshotBlobSHA256 != nil && *snap.SnapshotBlobSHA256 == sha256Hex {
							return true, nil
						}
					}
				}
			}
		}
		if next == "" {
			break
		}
		cursor = next
	}
	return false, nil
}

func bundleReferencesBlob(b *domain.VerificationBundle, sha string) bool {
	if b.StdoutBlobSHA256 != nil && *b.StdoutBlobSHA256 == sha {
		return true
	}
	if b.StderrBlobSHA256 != nil && *b.StderrBlobSHA256 == sha {
		return true
	}
	if b.AttestationBlobSHA256 != nil && *b.AttestationBlobSHA256 == sha {
		return true
	}
	for _, a := range b.Artifacts {
		if a.BlobSHA256 == sha {
			return true
		}
	}
	return false
}

// BundleResponse embeds canonical 03 §3.4.1 BundlePayload plus flat repository/UI fields.
type BundleResponse struct {
	verify.BundlePayload
	ChangeID         string   `json:"change_id"`
	TestsTotal       int      `json:"tests_total"`
	TestsPassed      int      `json:"tests_passed"`
	TestsFailed      int      `json:"tests_failed"`
	TestsSkipped     int      `json:"tests_skipped"`
	CoverageDeltaPct *float64 `json:"coverage_delta_pct"`
	FlakyTests       []string `json:"flaky_tests"`
	SASTSummaryJSON  string   `json:"sast_summary_json"`
	StdoutBlobSHA256 *string  `json:"stdout_blob_sha256"`
	StderrBlobSHA256 *string  `json:"stderr_blob_sha256"`
	DaggerCacheHit   bool     `json:"dagger_cache_hit"`
	ExternalRunURL   *string  `json:"external_run_url"`
	CreatedAt        string   `json:"created_at"`
}

type payloadWithTriggerMeta struct {
	BundleResponse
	BundleID            string `json:"bundle_id"`
	CoalescedByDebounce bool   `json:"coalesced_by_debounce"`
	RemainingRuns       int    `json:"remaining_runs"`
}

func buildVerificationBundleResponse(ctx context.Context, store domain.Store, b *domain.VerificationBundle) BundleResponse {
	var jjChangeID string
	if ch, err := store.GetChangeByID(ctx, b.ChangeID); err == nil && ch != nil {
		jjChangeID = ch.JJChangeID
	}

	var meta verify.BundleSummaryMeta
	if strings.TrimSpace(b.SASTSummaryJSON) != "" && b.SASTSummaryJSON != "{}" {
		_ = json.Unmarshal([]byte(b.SASTSummaryJSON), &meta)
	}

	testSummary := verify.TestSummaryPayload{
		Total:          b.TestsTotal,
		Passed:         b.TestsPassed,
		Failed:         b.TestsFailed,
		Skipped:        b.TestsSkipped,
		AffectedSubset: meta.AffectedPathsOnly,
	}
	if meta.TestSummary != nil {
		testSummary = *meta.TestSummary
		testSummary.AffectedSubset = testSummary.AffectedSubset || meta.AffectedPathsOnly
	}

	covDelta := verify.CoverageDeltaPayload{
		Available: b.CoverageDeltaPct != nil,
		DeltaPct:  b.CoverageDeltaPct,
	}
	if meta.CoverageDelta != nil {
		covDelta = *meta.CoverageDelta
	}

	flaky := verify.FlakyReportPayload{
		IsFlaky:        b.Status == domain.VerificationFlaky,
		FlakyTestNames: b.FlakyTests,
	}
	if meta.Flaky != nil {
		flaky = *meta.Flaky
	}
	if flaky.FlakyTestNames == nil {
		flaky.FlakyTestNames = []string{}
	}

	artifacts := make([]verify.BundleArtifactPayload, 0, len(b.Artifacts))
	for _, a := range b.Artifacts {
		uri := a.URI
		if uri == "" && a.BlobSHA256 != "" {
			uri = "verset://blobs/sha256/" + a.BlobSHA256
		}
		artifacts = append(artifacts, verify.BundleArtifactPayload{
			Kind:      a.Kind,
			SHA256:    a.BlobSHA256,
			SizeBytes: a.SizeBytes,
			MimeType:  a.MimeType,
			URI:       uri,
		})
	}

	cmd := b.Command
	if cmd == nil {
		cmd = []string{}
	}
	flakyTests := b.FlakyTests
	if flakyTests == nil {
		flakyTests = []string{}
	}

	return BundleResponse{
		BundlePayload: verify.BundlePayload{
			ID:                  b.ID,
			RepoID:              b.RepoID,
			StackID:             b.StackID,
			JJChangeID:          jjChangeID,
			RevisionID:          b.ChangeRevisionID,
			TreeSHA:             b.TreeSHA,
			IntentID:            b.IntentID,
			AgentRunID:          b.AgentRunID,
			RunnerKind:          verify.RunnerKind(b.RunnerKind),
			Status:              b.Status,
			EnvironmentDigest:   b.EnvironmentDigest,
			DaggerCacheHitRatio: meta.DaggerCacheHit,
			NetworkPolicy:       verify.NetworkMode(b.NetworkPolicy),
			Command:             cmd,
			ExitCode:            b.ExitCode,
			DurationMS:          b.DurationMS,
			StartedAt:           b.StartedAt,
			FinishedAt:          b.FinishedAt,
			TestSummary:         testSummary,
			CoverageDelta:       covDelta,
			StaticChecks:        meta.StaticChecks,
			Flaky:               flaky,
			Artifacts:           artifacts,
			Diagnostics:         b.Diagnostics,
			CoverageReport:      b.CoverageReport,
			AttestationFormat:   b.AttestationFormat,
			AttestationBlobSHA:  b.AttestationBlobSHA256,
		},
		ChangeID:         b.ChangeID,
		TestsTotal:       b.TestsTotal,
		TestsPassed:      b.TestsPassed,
		TestsFailed:      b.TestsFailed,
		TestsSkipped:     b.TestsSkipped,
		CoverageDeltaPct: b.CoverageDeltaPct,
		FlakyTests:       flakyTests,
		SASTSummaryJSON:  b.SASTSummaryJSON,
		StdoutBlobSHA256: b.StdoutBlobSHA256,
		StderrBlobSHA256: b.StderrBlobSHA256,
		DaggerCacheHit:   b.DaggerCacheHit,
		ExternalRunURL:   b.ExternalRunURL,
		CreatedAt:        b.CreatedAt,
	}
}

func decodeTextOrBase64(b64, text, label string) ([]byte, error) {
	if strings.TrimSpace(b64) != "" {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
		if err != nil {
			return nil, fmt.Errorf("%w: invalid %s_base64: %v", domain.ErrInvalidInput, label, err)
		}
		return raw, nil
	}
	if text != "" {
		return []byte(text), nil
	}
	return nil, nil
}

func isValidSHA256Hex(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func otlpAttrsToMap(kvs []otlpKeyValue) map[string]any {
	out := make(map[string]any, len(kvs))
	for _, kv := range kvs {
		if kv.Value.StringValue != nil {
			out[kv.Key] = *kv.Value.StringValue
		} else if kv.Value.IntValue != nil {
			out[kv.Key] = anyToInt64(kv.Value.IntValue)
		} else if kv.Value.DoubleValue != nil {
			out[kv.Key] = *kv.Value.DoubleValue
		} else if kv.Value.BoolValue != nil {
			out[kv.Key] = *kv.Value.BoolValue
		}
	}
	return out
}

func mergeStringMaps(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

func attrString(m map[string]any, k string) string {
	v, ok := m[k]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return ""
}

func attrInt64(m map[string]any, k string) int64 {
	v, ok := m[k]
	if !ok || v == nil {
		return 0
	}
	return anyToInt64(v)
}

func attrFloat64(m map[string]any, k string) float64 {
	v, ok := m[k]
	if !ok || v == nil {
		return 0
	}
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return f
		}
	}
	return 0
}

func anyToInt64(v any) int64 {
	switch n := v.(type) {
	case int64:
		return n
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed
		}
	}
	return 0
}

func firstNonZeroInt64(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

// Keep unused error import avoided cleanly; wrap errors helper if needed.
var _ = errors.Is
