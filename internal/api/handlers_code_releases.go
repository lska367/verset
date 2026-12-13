package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const (
	defaultBlobReadMaxBytes int64 = 1 << 20  // 1 MiB
	maxBlobReadBytes        int64 = 10 << 20 // 10 MiB
	maxReleaseAssetBytes    int64 = 64 << 20 // 64 MiB
)

// repoBrowser captures the read/browse/ref/codeowners methods implemented by *jjengine.Service.
type repoBrowser interface {
	ListTree(ctx context.Context, repoPath, ref, dirPath string) ([]jjengine.TreeEntry, error)
	ReadFile(ctx context.Context, repoPath, ref, filePath string, maxBytes int64) (*jjengine.FileBlob, error)
	ListBranches(ctx context.Context, repoPath string) ([]jjengine.BranchInfo, error)
	CreateBranch(ctx context.Context, repoPath, name, targetRef string) (*jjengine.BranchInfo, error)
	DeleteBranch(ctx context.Context, repoPath, name string) error
	ListTags(ctx context.Context, repoPath string) ([]jjengine.TagInfo, error)
	CreateTag(ctx context.Context, repoPath, name, targetRef, message, taggerName, taggerEmail string) (*jjengine.TagInfo, error)
	DeleteTag(ctx context.Context, repoPath, name string) error
	ListCommits(ctx context.Context, repoPath, ref, pathFilter string, limit, offset int) ([]jjengine.CommitInfo, error)
	BlameFile(ctx context.Context, repoPath, ref, filePath string) ([]jjengine.BlameLine, error)
	CompareRefs(ctx context.Context, repoPath, baseRef, headRef string) (*jjengine.CompareResult, error)
	ArchiveRef(ctx context.Context, repoPath, ref, format string, w io.Writer) error
	LoadCodeOwners(ctx context.Context, repoPath, ref string) (*jjengine.CodeOwnersFile, error)
}

func (s *Router) getRepoBrowser() (repoBrowser, bool) {
	b, ok := s.engine.(repoBrowser)
	return b, ok && b != nil
}

// --- Code Browser: Tree, Blob, Blame, Commits ---

func (s *Router) handleRepoTree(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = repo.DefaultBranch
	}
	dirPath := strings.TrimSpace(r.URL.Query().Get("path"))

	act, _ := actorFromContext(ctx)
	pol, _ := repo.Policy()
	if act.IsAgent && dirPath != "" && len(pol.ReadDenyPathGlobs) > 0 {
		if _, vErr := auth.ValidateReadPath(dirPath, pol.ReadDenyPathGlobs); vErr != nil {
			mapAndWriteError(w, r, vErr)
			return
		}
	}

	entries, err := browser.ListTree(ctx, repo.ID, ref, dirPath)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if act.IsAgent && len(pol.ReadDenyPathGlobs) > 0 {
		filtered := make([]jjengine.TreeEntry, 0, len(entries))
		for _, e := range entries {
			if auth.IsReadDenied(e.Path, pol.ReadDenyPathGlobs) {
				continue
			}
			filtered = append(filtered, e)
		}
		entries = filtered
	}
	if entries == nil {
		entries = []jjengine.TreeEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":     ref,
		"path":    dirPath,
		"entries": entries,
	})
}

func (s *Router) handleRepoBlob(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = repo.DefaultBranch
	}
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "path query parameter is required")
		return
	}

	act, _ := actorFromContext(ctx)
	if act.IsAgent {
		pol, _ := repo.Policy()
		if _, vErr := auth.ValidateReadPath(filePath, pol.ReadDenyPathGlobs); vErr != nil {
			mapAndWriteError(w, r, vErr)
			return
		}
	}

	maxBytes := defaultBlobReadMaxBytes
	if rawMax := strings.TrimSpace(r.URL.Query().Get("max_bytes")); rawMax != "" {
		n, parseErr := strconv.ParseInt(rawMax, 10, 64)
		if parseErr != nil || n <= 0 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid max_bytes parameter")
			return
		}
		if n > maxBlobReadBytes {
			n = maxBlobReadBytes
		}
		maxBytes = n
	}

	blob, err := browser.ReadFile(ctx, repo.ID, ref, filePath, maxBytes)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, blob)
}

func (s *Router) handleRepoBlame(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = repo.DefaultBranch
	}
	filePath := strings.TrimSpace(r.URL.Query().Get("path"))
	if filePath == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "path query parameter is required")
		return
	}

	act, _ := actorFromContext(ctx)
	if act.IsAgent {
		pol, _ := repo.Policy()
		if _, vErr := auth.ValidateReadPath(filePath, pol.ReadDenyPathGlobs); vErr != nil {
			mapAndWriteError(w, r, vErr)
			return
		}
	}

	lines, err := browser.BlameFile(ctx, repo.ID, ref, filePath)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if lines == nil {
		lines = []jjengine.BlameLine{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":   ref,
		"path":  filePath,
		"lines": lines,
	})
}

func (s *Router) handleRepoCommits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = repo.DefaultBranch
	}
	pathFilter := strings.TrimSpace(r.URL.Query().Get("path"))

	limit := 50
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid limit parameter")
			return
		}
		if n > 500 {
			n = 500
		}
		limit = n
	}
	offset := 0
	if rawOff := strings.TrimSpace(r.URL.Query().Get("offset")); rawOff != "" {
		n, err := strconv.Atoi(rawOff)
		if err != nil || n < 0 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid offset parameter")
			return
		}
		offset = n
	}

	commits, err := browser.ListCommits(ctx, repo.ID, ref, pathFilter, limit, offset)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if commits == nil {
		commits = []jjengine.CommitInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ref":    ref,
		"path":   pathFilter,
		"limit":  limit,
		"offset": offset,
		"items":  commits,
	})
}

// --- Branches & Tags ---

func (s *Router) handleListBranches(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	branches, err := browser.ListBranches(ctx, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(branches, ""))
}

type createBranchRequest struct {
	Name      string `json:"name"`
	TargetRef string `json:"target_ref"`
}

func (s *Router) handleCreateBranch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	var req createBranchRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "branch name is required")
		return
	}
	targetRef := strings.TrimSpace(req.TargetRef)
	if targetRef == "" {
		targetRef = repo.DefaultBranch
	}
	branch, err := browser.CreateBranch(ctx, repo.ID, name, targetRef)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	act, _ := actorFromContext(ctx)
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "vcs.branch_created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "branch",
		ResourceID:   &branch.Name,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"branch": branch.Name, "commit_sha": branch.CommitSHA}),
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusCreated, branch)
}

func isBranchProtected(branchName string, repo *domain.Repository) bool {
	b := strings.TrimPrefix(strings.TrimSpace(branchName), "refs/heads/")
	if b == "" {
		return false
	}
	if repo != nil && strings.TrimSpace(repo.DefaultBranch) != "" && b == strings.TrimSpace(repo.DefaultBranch) {
		return true
	}
	if repo != nil {
		if pol, err := repo.Policy(); err == nil {
			for _, pat := range pol.ProtectedBranches {
				p := strings.TrimPrefix(strings.TrimSpace(pat), "refs/heads/")
				if p == "" {
					continue
				}
				if p == b {
					return true
				}
				if matched, mErr := doublestar.Match(p, b); mErr == nil && matched {
					return true
				}
			}
		}
	}
	return false
}

func (s *Router) handleDeleteBranch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	branchName := strings.TrimSpace(chi.URLParam(r, "*"))
	if branchName == "" {
		branchName = strings.TrimSpace(chi.URLParam(r, "branch"))
	}
	if branchName == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "branch name is required")
		return
	}
	if isBranchProtected(branchName, repo) {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN", fmt.Sprintf("branch %q is protected and cannot be deleted", branchName))
		return
	}
	if err := browser.DeleteBranch(ctx, repo.ID, branchName); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	act, _ := actorFromContext(ctx)
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "vcs.branch_deleted",
		Severity:     domain.AuditSeverityWarning,
		ResourceType: "branch",
		ResourceID:   &branchName,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"branch": branchName}),
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"branch":  branchName,
	})
}

func (s *Router) handleListTags(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	tags, err := browser.ListTags(ctx, repo.ID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(tags, ""))
}

type createTagRequest struct {
	Name      string `json:"name"`
	TargetRef string `json:"target_ref"`
	Message   string `json:"message"`
}

func (s *Router) handleCreateTag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	var req createTagRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "tag name is required")
		return
	}
	if s.releaseStore != nil {
		if locked, lErr := s.releaseStore.IsTagLockedImmutable(ctx, repo.ID, name); lErr == nil && locked {
			mapAndWriteError(w, r, fmt.Errorf("%w: tag %q is locked by an immutable release", domain.ErrReleaseImmutable, name))
			return
		}
	}

	targetRef := strings.TrimSpace(req.TargetRef)
	if targetRef == "" {
		targetRef = repo.DefaultBranch
	}
	act, _ := actorFromContext(ctx)
	taggerName := "Verset"
	taggerEmail := "noreply@verset.dev"
	if act.User != nil {
		if strings.TrimSpace(act.User.DisplayName) != "" {
			taggerName = act.User.DisplayName
		} else if strings.TrimSpace(act.User.Username) != "" {
			taggerName = act.User.Username
		}
		if strings.TrimSpace(act.User.Email) != "" {
			taggerEmail = act.User.Email
		}
	}

	tag, err := browser.CreateTag(ctx, repo.ID, name, targetRef, req.Message, taggerName, taggerEmail)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "vcs.tag_created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "tag",
		ResourceID:   &tag.Name,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"tag": tag.Name, "commit_sha": tag.CommitSHA}),
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusCreated, tag)
}

func (s *Router) handleDeleteTag(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	tagName := strings.TrimSpace(chi.URLParam(r, "*"))
	if tagName == "" {
		tagName = strings.TrimSpace(chi.URLParam(r, "tag"))
	}
	if tagName == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "tag name is required")
		return
	}
	if s.releaseStore != nil {
		if locked, lErr := s.releaseStore.IsTagLockedImmutable(ctx, repo.ID, tagName); lErr == nil && locked {
			mapAndWriteError(w, r, fmt.Errorf("%w: tag %q is locked by an immutable release", domain.ErrReleaseImmutable, tagName))
			return
		}
	}
	if err := browser.DeleteTag(ctx, repo.ID, tagName); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	act, _ := actorFromContext(ctx)
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "vcs.tag_deleted",
		Severity:     domain.AuditSeverityWarning,
		ResourceType: "tag",
		ResourceID:   &tagName,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"tag": tagName}),
		CreatedAt:    domain.FormatUTC(s.nowFn()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"tag":     tagName,
	})
}

// --- Compare, Archive, CODEOWNERS, AGENTS.md, Search ---

func (s *Router) handleCompareRefs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	base := strings.TrimSpace(r.URL.Query().Get("base"))
	if base == "" {
		base = repo.DefaultBranch
	}
	head := strings.TrimSpace(r.URL.Query().Get("head"))
	if head == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "head query parameter is required")
		return
	}
	res, err := browser.CompareRefs(ctx, repo.ID, base, head)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	act, _ := actorFromContext(ctx)
	if act.IsAgent {
		pol, _ := repo.Policy()
		if len(pol.ReadDenyPathGlobs) > 0 {
			res = filterCompareResultForAgent(res, pol.ReadDenyPathGlobs)
		}
	}
	writeJSON(w, http.StatusOK, res)
}

func filterCompareResultForAgent(res *jjengine.CompareResult, denyGlobs []string) *jjengine.CompareResult {
	if res == nil || len(denyGlobs) == 0 {
		return res
	}
	out := *res
	allowed := make([]jjengine.DiffFile, 0, len(res.Files))
	redactedAny := false
	for _, f := range res.Files {
		if (f.Path != "" && auth.IsReadDenied(f.Path, denyGlobs)) ||
			(f.OldPath != "" && auth.IsReadDenied(f.OldPath, denyGlobs)) {
			redactedAny = true
			continue
		}
		allowed = append(allowed, f)
	}
	out.Files = allowed
	if redactedAny {
		var diffBuf strings.Builder
		for _, f := range allowed {
			if strings.TrimSpace(f.UnifiedDiff) == "" {
				continue
			}
			if diffBuf.Len() > 0 && !strings.HasSuffix(diffBuf.String(), "\n") {
				diffBuf.WriteByte('\n')
			}
			diffBuf.WriteString(f.UnifiedDiff)
		}
		out.UnifiedDiff = diffBuf.String()
	}
	return &out
}

type lazyArchiveWriter struct {
	w           http.ResponseWriter
	contentType string
	disposition string
	started     bool
}

func (lw *lazyArchiveWriter) Write(p []byte) (int, error) {
	if !lw.started {
		lw.started = true
		lw.w.Header().Set("Content-Type", lw.contentType)
		lw.w.Header().Set("Content-Disposition", lw.disposition)
		lw.w.Header().Set("X-Content-Type-Options", "nosniff")
		lw.w.WriteHeader(http.StatusOK)
	}
	return lw.w.Write(p)
}

func (s *Router) handleArchiveRef(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.IsAgent {
		writeProblem(w, r, http.StatusForbidden, "FORBIDDEN_HUMAN_ONLY", "agent capability tokens (vsc_) cannot download full repository archives")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}

	ref := strings.TrimSpace(chi.URLParam(r, "*"))
	if ref == "" {
		ref = strings.TrimSpace(chi.URLParam(r, "ref"))
	}
	if ref == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "ref path parameter is required")
		return
	}
	format := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format")))
	if format == "" {
		switch {
		case strings.HasSuffix(strings.ToLower(ref), ".tar.gz"):
			ref = ref[:len(ref)-len(".tar.gz")]
			format = "tar.gz"
		case strings.HasSuffix(strings.ToLower(ref), ".tgz"):
			ref = ref[:len(ref)-len(".tgz")]
			format = "tar.gz"
		case strings.HasSuffix(strings.ToLower(ref), ".zip"):
			ref = ref[:len(ref)-len(".zip")]
			format = "zip"
		case strings.HasSuffix(strings.ToLower(ref), ".tar"):
			ref = ref[:len(ref)-len(".tar")]
			format = "tar"
		default:
			format = "tar.gz"
		}
	}

	var contentType, ext string
	switch format {
	case "tar.gz", "tgz":
		format = "tar.gz"
		contentType = "application/gzip"
		ext = "tar.gz"
	case "zip":
		contentType = "application/zip"
		ext = "zip"
	case "tar":
		contentType = "application/x-tar"
		ext = "tar"
	default:
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "unsupported archive format (use tar.gz, zip, or tar)")
		return
	}

	safeRef := strings.NewReplacer("/", "-", "..", "-", " ", "_").Replace(ref)
	filename := fmt.Sprintf("%s-%s.%s", repo.Name, safeRef, ext)
	lw := &lazyArchiveWriter{
		w:           w,
		contentType: contentType,
		disposition: mime.FormatMediaType("attachment", map[string]string{"filename": filename}),
	}
	if err := browser.ArchiveRef(ctx, repo.ID, ref, format, lw); err != nil {
		if !lw.started {
			mapAndWriteError(w, r, err)
		}
		return
	}
}

func (s *Router) handleCodeOwners(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository browser is not available")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	if ref == "" {
		ref = repo.DefaultBranch
	}

	var queryPaths []string
	for _, raw := range r.URL.Query()["paths"] {
		for _, part := range strings.Split(raw, ",") {
			if p := strings.TrimSpace(part); p != "" {
				queryPaths = append(queryPaths, p)
			}
		}
	}

	co, err := browser.LoadCodeOwners(ctx, repo.ID, ref)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{
				"found":           false,
				"ref":             ref,
				"path":            "",
				"rules":           []jjengine.CodeOwnerRule{},
				"matches":         map[string][]string{},
				"required_owners": []string{},
			})
			return
		}
		mapAndWriteError(w, r, err)
		return
	}

	matches := map[string][]string{}
	required := []string{}
	if len(queryPaths) > 0 {
		matches = co.MatchPaths(queryPaths)
		required = co.RequiredOwners(queryPaths)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"found":           true,
		"ref":             co.Ref,
		"path":            co.Path,
		"rules":           co.Rules,
		"matches":         matches,
		"required_owners": required,
	})
}

func (s *Router) handleAgentsMD(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	subpath := strings.TrimSpace(r.URL.Query().Get("subpath"))
	maxTokens := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("max_tokens")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			maxTokens = n
		}
	}

	if s.repoMap != nil {
		res, err := s.repoMap.ReadAgentsMD(ctx, repo.ID, ref, subpath, maxTokens)
		if err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}

	browser, ok := s.getRepoBrowser()
	if !ok {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "AGENTS.md reader is not available")
		return
	}
	if ref == "" {
		ref = repo.DefaultBranch
	}
	blob, err := browser.ReadFile(ctx, repo.ID, ref, "AGENTS.md", defaultBlobReadMaxBytes)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path":    blob.Path,
		"ref":     blob.Ref,
		"content": blob.Content,
	})
}

func (s *Router) handleSearchCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.repoMap == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "code search service is not configured")
		return
	}
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "q query parameter is required")
		return
	}
	ref := strings.TrimSpace(r.URL.Query().Get("ref"))
	var pathGlobs []string
	for _, raw := range r.URL.Query()["path_glob"] {
		for _, g := range strings.Split(raw, ",") {
			if trimmed := strings.TrimSpace(g); trimmed != "" {
				pathGlobs = append(pathGlobs, trimmed)
			}
		}
	}
	maxResults := 0
	if rawLim := strings.TrimSpace(r.URL.Query().Get("limit")); rawLim != "" {
		n, err := strconv.Atoi(rawLim)
		if err != nil || n < 1 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid limit parameter")
			return
		}
		maxResults = n
	}
	isRegex := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("is_regex")), "true")
	caseSensitive := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("case_sensitive")), "true")

	pol, _ := repo.Policy()
	res, err := s.repoMap.SearchLexical(ctx, repomap.LexicalSearchRequest{
		RepoID:            repo.ID,
		Query:             query,
		IsRegex:           isRegex,
		CaseSensitive:     caseSensitive,
		Ref:               ref,
		PathGlobs:         pathGlobs,
		ReadDenyPathGlobs: pol.ReadDenyPathGlobs,
		MaxResults:        maxResults,
	})
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// --- Persistent Repository Memory ---

func (s *Router) handleListRepoMemory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.memoryStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository memory store is not available")
		return
	}
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	entries, err := s.memoryStore.ListRepoMemoryEntries(ctx, repo.ID, category)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newPageResponse(entries, ""))
}

func (s *Router) handleGetRepoMemory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.memoryStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository memory store is not available")
		return
	}
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	entry, err := s.memoryStore.GetRepoMemoryEntry(ctx, repo.ID, key)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

type upsertRepoMemoryRequest struct {
	Key         string `json:"key"`
	Category    string `json:"category"`
	Content     string `json:"content"`
	SourceRunID string `json:"source_run_id"`
}

func (s *Router) authorizeAgentMemoryMutation(ctx context.Context, r *http.Request, repo *domain.Repository, act Actor) error {
	if !act.IsAgent {
		return nil
	}
	if act.Claims == nil {
		return fmt.Errorf("%w: missing agent token claims", domain.ErrTokenInvalid)
	}
	scope := domain.ScopeWriteChanges
	if !act.Claims.HasScope(scope) && act.Claims.HasScope(domain.ScopeWriteTelemetry) {
		scope = domain.ScopeWriteTelemetry
	}
	return s.tokens.AuthorizeToolOrAction(ctx, act.Claims, auth.ActionAuthRequest{
		Action:        auth.ActionReportTelemetry,
		RequiredScope: scope,
		TargetRepoID:  repo.ID,
		ClientIP:      clientIP(r),
		RequestID:     auth.RequestIDFromContext(ctx),
	})
}

func (s *Router) handleUpsertRepoMemory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if err := s.authorizeAgentMemoryMutation(ctx, r, repo, act); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if s.memoryStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository memory store is not available")
		return
	}
	var req upsertRepoMemoryRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if key == "" {
		key = strings.TrimSpace(req.Key)
	}
	if key == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "memory key is required")
		return
	}
	category := strings.TrimSpace(req.Category)
	if category == "" {
		category = "architecture"
	}

	updatedBy := act.UserID()
	if act.IsAgent && act.Claims != nil && act.Claims.AgentIdentityID != "" {
		updatedBy = "agent:" + act.Claims.AgentIdentityID
	}

	now := domain.FormatUTC(s.nowFn())
	entry := &domain.RepoMemoryEntry{
		MemoryID:    domain.MustNewID(),
		RepoID:      repo.ID,
		Key:         key,
		Category:    category,
		Content:     req.Content,
		SourceRunID: strings.TrimSpace(req.SourceRunID),
		UpdatedBy:   updatedBy,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.memoryStore.UpsertRepoMemoryEntry(ctx, entry); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if loaded, lErr := s.memoryStore.GetRepoMemoryEntry(ctx, repo.ID, key); lErr == nil && loaded != nil {
		entry = loaded
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Router) handleDeleteRepoMemory(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	act, _ := actorFromContext(ctx)
	if err := s.authorizeAgentMemoryMutation(ctx, r, repo, act); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if s.memoryStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "repository memory store is not available")
		return
	}
	key := strings.TrimSpace(chi.URLParam(r, "key"))
	if err := s.memoryStore.DeleteRepoMemoryEntry(ctx, repo.ID, key); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted": true,
		"key":     key,
	})
}

// --- Releases, Immutable Release Lock & Release Assets ---

type releaseWithAssetsResponse struct {
	*domain.Release
	Assets []domain.ReleaseAsset `json:"assets"`
}

func (s *Router) handleListReleases(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store is not available")
		return
	}
	cursor, limit, err := parsePagination(r)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	releases, nextCursor, err := s.releaseStore.ListReleasesByRepo(ctx, repo.ID, cursor, limit)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	items := make([]releaseWithAssetsResponse, 0, len(releases))
	for i := range releases {
		rel := releases[i]
		assets, _ := s.releaseStore.ListReleaseAssets(ctx, rel.ReleaseID)
		if assets == nil {
			assets = []domain.ReleaseAsset{}
		}
		items = append(items, releaseWithAssetsResponse{
			Release: &rel,
			Assets:  assets,
		})
	}
	writeJSON(w, http.StatusOK, newPageResponse(items, nextCursor))
}

type createReleaseRequest struct {
	TagName         string `json:"tag_name"`
	TargetCommitish string `json:"target_commitish"`
	Name            string `json:"name"`
	BodyMarkdown    string `json:"body_markdown"`
	IsDraft         bool   `json:"is_draft"`
	IsPrerelease    bool   `json:"is_prerelease"`
}

func (s *Router) handleCreateRelease(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store is not available")
		return
	}
	act, _ := actorFromContext(ctx)
	if act.User == nil {
		writeProblem(w, r, http.StatusUnauthorized, "UNAUTHORIZED", "human user required")
		return
	}
	var req createReleaseRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	tagName := strings.TrimSpace(req.TagName)
	if tagName == "" {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "tag_name is required")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = tagName
	}
	target := strings.TrimSpace(req.TargetCommitish)
	if target == "" {
		target = repo.DefaultBranch
	}

	now := domain.FormatUTC(s.nowFn())
	var publishedAt *string
	if !req.IsDraft {
		p := now
		publishedAt = &p
	}

	rel := &domain.Release{
		ReleaseID:       domain.MustNewID(),
		RepoID:          repo.ID,
		TagName:         tagName,
		TargetCommitish: target,
		Name:            name,
		BodyMarkdown:    req.BodyMarkdown,
		IsDraft:         req.IsDraft,
		IsPrerelease:    req.IsPrerelease,
		IsImmutable:     false,
		CreatedByUserID: act.User.ID,
		PublishedAt:     publishedAt,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if err := s.releaseStore.CreateRelease(ctx, rel); err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  &act.User.ID,
		EventType:    "release.created",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "release",
		ResourceID:   &rel.ReleaseID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{"tag_name": rel.TagName, "is_draft": rel.IsDraft}),
		CreatedAt:    now,
	})

	if !rel.IsDraft && s.events != nil {
		_ = s.events.Emit(ctx, events.Event{
			Type:   events.EventReleasePublished,
			RepoID: repo.ID,
			Payload: map[string]any{
				"release_id": rel.ReleaseID,
				"tag_name":   rel.TagName,
				"name":       rel.Name,
			},
		}, nil, "Release published: "+rel.Name, fmt.Sprintf("Release %s (%s) was published.", rel.Name, rel.TagName), "release", rel.ReleaseID)
	}

	writeJSON(w, http.StatusCreated, releaseWithAssetsResponse{
		Release: rel,
		Assets:  []domain.ReleaseAsset{},
	})
}

func (s *Router) handleGetRelease(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store is not available")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	assets, err := s.releaseStore.ListReleaseAssets(ctx, rel.ReleaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if assets == nil {
		assets = []domain.ReleaseAsset{}
	}
	writeJSON(w, http.StatusOK, releaseWithAssetsResponse{
		Release: rel,
		Assets:  assets,
	})
}

type patchReleaseRequest struct {
	TagName         *string `json:"tag_name"`
	TargetCommitish *string `json:"target_commitish"`
	Name            *string `json:"name"`
	BodyMarkdown    *string `json:"body_markdown"`
	IsDraft         *bool   `json:"is_draft"`
	IsPrerelease    *bool   `json:"is_prerelease"`
}

func (s *Router) handlePatchRelease(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store is not available")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	if rel.IsImmutable {
		mapAndWriteError(w, r, domain.ErrReleaseImmutable)
		return
	}

	var req patchReleaseRequest
	if err := decodeJSON(w, r, &req, defaultMaxJSONBodyBytes); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if req.TagName != nil && strings.TrimSpace(*req.TagName) != "" {
		rel.TagName = strings.TrimSpace(*req.TagName)
	}
	if req.TargetCommitish != nil && strings.TrimSpace(*req.TargetCommitish) != "" {
		rel.TargetCommitish = strings.TrimSpace(*req.TargetCommitish)
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		rel.Name = strings.TrimSpace(*req.Name)
	}
	if req.BodyMarkdown != nil {
		rel.BodyMarkdown = *req.BodyMarkdown
	}
	wasDraft := rel.IsDraft
	if req.IsDraft != nil {
		rel.IsDraft = *req.IsDraft
	}
	if req.IsPrerelease != nil {
		rel.IsPrerelease = *req.IsPrerelease
	}
	now := domain.FormatUTC(s.nowFn())
	if wasDraft && !rel.IsDraft && rel.PublishedAt == nil {
		p := now
		rel.PublishedAt = &p
	}
	rel.UpdatedAt = now

	if err := s.releaseStore.UpdateRelease(ctx, rel); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	assets, _ := s.releaseStore.ListReleaseAssets(ctx, rel.ReleaseID)
	if assets == nil {
		assets = []domain.ReleaseAsset{}
	}
	writeJSON(w, http.StatusOK, releaseWithAssetsResponse{
		Release: rel,
		Assets:  assets,
	})
}

func (s *Router) handleDeleteRelease(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store is not available")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	if err := s.releaseStore.DeleteRelease(ctx, rel.ReleaseID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":    true,
		"release_id": rel.ReleaseID,
	})
}

func (s *Router) handleLockReleaseImmutable(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil || s.blobs == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store or blob store is not available")
		return
	}
	signer := s.getAttestationSigner()
	if signer == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "attestation signer is not configured")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	if rel.IsImmutable {
		mapAndWriteError(w, r, domain.ErrReleaseImmutable)
		return
	}

	assets, err := s.releaseStore.ListReleaseAssets(ctx, rel.ReleaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}

	relToSign := *rel
	relToSign.IsImmutable = true
	relToSign.IsDraft = false
	if relToSign.PublishedAt == nil {
		p := domain.FormatUTC(s.nowFn())
		relToSign.PublishedAt = &p
	}

	envBytes, err := signer.SignRelease(repo, &relToSign, assets)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	attSHA, _, err := s.blobs.PutBlob(ctx, bytes.NewReader(envBytes))
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	s.recordRepoBlob(repo.ID, attSHA)

	if err := s.releaseStore.LockReleaseImmutable(ctx, rel.ReleaseID, attSHA); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	reloaded, err := s.releaseStore.GetReleaseByID(ctx, rel.ReleaseID)
	if err == nil && reloaded != nil {
		rel = reloaded
	}

	act, _ := actorFromContext(ctx)
	now := domain.FormatUTC(s.nowFn())
	_ = s.store.AppendAuditEvent(ctx, &domain.AuditEvent{
		ID:           domain.MustNewID(),
		RepoID:       &repo.ID,
		ActorUserID:  strPtrIfNonEmpty(act.UserID()),
		EventType:    "release.locked_immutable",
		Severity:     domain.AuditSeverityInfo,
		ResourceType: "release",
		ResourceID:   &rel.ReleaseID,
		Outcome:      domain.AuditOutcomeSucceeded,
		ClientIP:     strPtrIfNonEmpty(clientIP(r)),
		RequestID:    strPtrIfNonEmpty(auth.RequestIDFromContext(ctx)),
		MetadataJSON: mustMarshalJSONObject(map[string]any{
			"tag_name":                rel.TagName,
			"attestation_blob_sha256": attSHA,
			"assets_count":            len(assets),
		}),
		CreatedAt: now,
	})

	if s.events != nil {
		_ = s.events.Emit(ctx, events.Event{
			Type:   events.EventReleasePublished,
			RepoID: repo.ID,
			Payload: map[string]any{
				"release_id":              rel.ReleaseID,
				"tag_name":                rel.TagName,
				"is_immutable":            true,
				"attestation_blob_sha256": attSHA,
			},
		}, nil, "Immutable release locked: "+rel.Name, fmt.Sprintf("Release %s (%s) is now signed and immutable.", rel.Name, rel.TagName), "release", rel.ReleaseID)
	}

	if assets == nil {
		assets = []domain.ReleaseAsset{}
	}
	writeJSON(w, http.StatusOK, struct {
		*domain.Release
		Assets            []domain.ReleaseAsset    `json:"assets"`
		AttestationFormat domain.AttestationFormat `json:"attestation_format"`
		KeyID             string                   `json:"key_id"`
	}{
		Release:           rel,
		Assets:            assets,
		AttestationFormat: domain.AttestationInTotoDSSEV1,
		KeyID:             signer.KeyID(),
	})
}

type uploadReleaseAssetJSONRequest struct {
	Name          string `json:"name"`
	ContentType   string `json:"content_type"`
	ContentBase64 string `json:"content_base64"`
	ContentText   string `json:"content_text"`
}

func (s *Router) handleUploadReleaseAsset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil || s.blobs == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store or blob store is not available")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	if rel.IsImmutable {
		mapAndWriteError(w, r, domain.ErrReleaseImmutable)
		return
	}

	var (
		assetName   string
		contentType string
		dataReader  io.Reader
	)

	ctHeader := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, _ := mime.ParseMediaType(ctHeader)

	switch {
	case strings.EqualFold(mediaType, "multipart/form-data"):
		r.Body = http.MaxBytesReader(w, r.Body, maxReleaseAssetBytes)
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", fmt.Sprintf("invalid multipart upload: %v", err))
			return
		}
		file, hdr, err := r.FormFile("file")
		if err != nil {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "multipart form field 'file' is required")
			return
		}
		defer file.Close()
		assetName = firstNonEmpty(r.FormValue("name"), r.URL.Query().Get("name"), hdr.Filename)
		contentType = firstNonEmpty(r.FormValue("content_type"), hdr.Header.Get("Content-Type"), "application/octet-stream")
		dataReader = file

	case strings.EqualFold(mediaType, "application/json"):
		var req uploadReleaseAssetJSONRequest
		if err := decodeJSON(w, r, &req, maxReleaseAssetBytes); err != nil {
			mapAndWriteError(w, r, err)
			return
		}
		assetName = firstNonEmpty(req.Name, r.URL.Query().Get("name"))
		contentType = firstNonEmpty(req.ContentType, "application/octet-stream")
		var rawBytes []byte
		if strings.TrimSpace(req.ContentBase64) != "" {
			rawBytes, err = base64.StdEncoding.DecodeString(strings.TrimSpace(req.ContentBase64))
			if err != nil {
				writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "invalid content_base64")
				return
			}
		} else {
			rawBytes = []byte(req.ContentText)
		}
		dataReader = bytes.NewReader(rawBytes)

	default:
		r.Body = http.MaxBytesReader(w, r.Body, maxReleaseAssetBytes)
		assetName = strings.TrimSpace(r.URL.Query().Get("name"))
		contentType = firstNonEmpty(mediaType, "application/octet-stream")
		dataReader = r.Body
	}

	assetName = path.Base(strings.TrimSpace(assetName))
	if assetName == "" || assetName == "." || assetName == "/" || strings.Contains(assetName, "..") {
		writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "valid asset name is required")
		return
	}

	blobSHA, sizeBytes, err := s.blobs.PutBlob(ctx, dataReader)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	s.recordRepoBlob(repo.ID, blobSHA)

	asset := &domain.ReleaseAsset{
		AssetID:     domain.MustNewID(),
		ReleaseID:   rel.ReleaseID,
		RepoID:      repo.ID,
		Name:        assetName,
		ContentType: contentType,
		SizeBytes:   sizeBytes,
		BlobSHA256:  blobSHA,
		CreatedAt:   domain.FormatUTC(s.nowFn()),
	}
	if err := s.releaseStore.CreateReleaseAsset(ctx, asset); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, asset)
}

func (s *Router) handleDownloadReleaseAsset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil || s.blobs == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store or blob store is not available")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	assetID := strings.TrimSpace(chi.URLParam(r, "asset_id"))

	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	asset, err := s.releaseStore.GetReleaseAssetByID(ctx, assetID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if asset.ReleaseID != rel.ReleaseID || asset.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release asset not found")
		return
	}

	rc, sizeBytes, err := s.blobs.OpenBlob(ctx, asset.BlobSHA256)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	defer rc.Close()

	_ = s.releaseStore.IncrementReleaseAssetDownloads(ctx, asset.AssetID)

	ct := asset.ContentType
	if strings.TrimSpace(ct) == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": asset.Name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", `"`+asset.BlobSHA256+`"`)
	w.Header().Set("Content-Length", strconv.FormatInt(sizeBytes, 10))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rc)
}

func (s *Router) handleDeleteReleaseAsset(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	repo, ok := repoFromContext(ctx)
	if !ok {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "repository not found")
		return
	}
	if s.releaseStore == nil {
		writeProblem(w, r, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "release store is not available")
		return
	}
	releaseID := strings.TrimSpace(chi.URLParam(r, "release_id"))
	assetID := strings.TrimSpace(chi.URLParam(r, "asset_id"))

	rel, err := s.releaseStore.GetReleaseByID(ctx, releaseID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if rel.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release not found in repository")
		return
	}
	asset, err := s.releaseStore.GetReleaseAssetByID(ctx, assetID)
	if err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	if asset.ReleaseID != rel.ReleaseID || asset.RepoID != repo.ID {
		writeProblem(w, r, http.StatusNotFound, "NOT_FOUND", "release asset not found")
		return
	}
	if err := s.releaseStore.DeleteReleaseAsset(ctx, asset.AssetID); err != nil {
		mapAndWriteError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"deleted":  true,
		"asset_id": asset.AssetID,
	})
}
