package gitgw

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

var gitProtocolPattern = regexp.MustCompile(`^version=[12]$`)

// GatewayDeps carries shared dependencies for both Smart HTTP and SSH Git gateways.
type GatewayDeps struct {
	Config         *config.Config
	Repos          domain.RepositoryStore
	Access         domain.RepoAccessStore
	Users          domain.UserStore
	Tokens         *auth.TokenService
	Audits         domain.AuditStore
	Hooks          *HookServer
	GitBin         string
	SSHHostKeyPath string
}

// HTTPHandler implements Git Smart HTTP (`info/refs`, `git-upload-pack`, `git-receive-pack`)
// over chi/v5 with vsp_/vsc_ bearer/basic auth, Git Wire Protocol v2, gzip decompression,
// and PushLease hook coordination.
type HTTPHandler struct {
	cfg    *config.Config
	repos  domain.RepositoryStore
	access domain.RepoAccessStore
	tokens *auth.TokenService
	audits domain.AuditStore
	hooks  *HookServer
	gitBin string
	router chi.Router
}

// NewHTTPHandler validates dependencies and constructs a Smart HTTP handler.
func NewHTTPHandler(deps GatewayDeps) (*HTTPHandler, error) {
	if deps.Config == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if deps.Repos == nil {
		return nil, fmt.Errorf("%w: nil RepositoryStore", domain.ErrInvalidInput)
	}
	if deps.Tokens == nil {
		return nil, fmt.Errorf("%w: nil TokenService", domain.ErrInvalidInput)
	}
	if deps.Hooks == nil {
		return nil, fmt.Errorf("%w: nil HookServer", domain.ErrInvalidInput)
	}
	gitBin, err := resolveGitBinary(deps.Config, deps.GitBin)
	if err != nil {
		return nil, err
	}

	h := &HTTPHandler{
		cfg:    deps.Config,
		repos:  deps.Repos,
		access: resolveRepoAccessStore(deps.Access, deps.Repos),
		tokens: deps.Tokens,
		audits: deps.Audits,
		hooks:  deps.Hooks,
		gitBin: gitBin,
	}
	h.router = h.buildRouter()
	return h, nil
}

// Routes returns a chi.Router serving the Smart HTTP Git endpoints.
func (h *HTTPHandler) Routes() chi.Router {
	return h.router
}

// Mount attaches Smart HTTP Git routes onto an existing chi.Router.
func (h *HTTPHandler) Mount(r chi.Router) {
	r.Get("/{owner}/{repo}/info/refs", h.handleInfoRefs)
	r.Post("/{owner}/{repo}/git-upload-pack", h.handleUploadPack)
	r.Post("/{owner}/{repo}/git-receive-pack", h.handleReceivePack)
}

// ServeHTTP satisfies http.Handler.
func (h *HTTPHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.router.ServeHTTP(w, r)
}

func (h *HTTPHandler) buildRouter() chi.Router {
	r := chi.NewRouter()
	h.Mount(r)
	return r
}

func (h *HTTPHandler) handleInfoRefs(w http.ResponseWriter, r *http.Request) {
	service := strings.TrimSpace(r.URL.Query().Get("service"))
	if service != "git-upload-pack" && service != "git-receive-pack" {
		http.Error(w, "unsupported git service", http.StatusForbidden)
		return
	}

	repo, authCtx, ok := h.resolveAndAuthorize(w, r, service)
	if !ok {
		return
	}

	gitDir, ok := h.verifiedRepoGitDir(w, repo.ID)
	if !ok {
		return
	}

	gitProto, err := normalizeGitProtocol(r.Header.Get("Git-Protocol"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	subcmd := strings.TrimPrefix(service, "git-")
	cmd := exec.CommandContext(r.Context(), h.gitBin, subcmd, "--stateless-rpc", "--advertise-refs", gitDir)
	env := sanitizedGitEnv(gitProto)
	if service == "git-receive-pack" {
		// Pass identity context for consistency if Git evaluates hooks during refs inspection.
		pushTxID, hookEnv := h.hooks.RegisterPushSession(authCtx.toPushSessionParams(repo.ID))
		defer h.hooks.ReleasePushSession(pushTxID)
		env = append(env, hookEnv...)
	}
	cmd.Env = env

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "failed to prepare git advertisement", http.StatusInternalServerError)
		return
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		http.Error(w, fmt.Sprintf("failed to start git %s: %v", subcmd, err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	_ = WriteServiceAdvertisementPrefix(w, service)
	_, _ = copyBuffer32K(flushWriter{w: w}, stdout)
	_ = cmd.Wait()
}

func (h *HTTPHandler) handleUploadPack(w http.ResponseWriter, r *http.Request) {
	repo, _, ok := h.resolveAndAuthorize(w, r, "git-upload-pack")
	if !ok {
		return
	}
	gitDir, ok := h.verifiedRepoGitDir(w, repo.ID)
	if !ok {
		return
	}
	h.runStatelessPack(w, r, gitDir, "upload-pack", nil)
}

func (h *HTTPHandler) handleReceivePack(w http.ResponseWriter, r *http.Request) {
	repo, authCtx, ok := h.resolveAndAuthorize(w, r, "git-receive-pack")
	if !ok {
		return
	}
	gitDir, ok := h.verifiedRepoGitDir(w, repo.ID)
	if !ok {
		return
	}
	pushTxID, hookEnv := h.hooks.RegisterPushSession(authCtx.toPushSessionParams(repo.ID))
	defer h.hooks.ReleasePushSession(pushTxID)

	h.runStatelessPack(w, r, gitDir, "receive-pack", hookEnv)
}

func (h *HTTPHandler) runStatelessPack(w http.ResponseWriter, r *http.Request, gitDir, subcmd string, extraEnv []string) {
	gitProto, err := normalizeGitProtocol(r.Header.Get("Git-Protocol"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	reqBody, closeBody, err := wrapOptionalGzipBody(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	defer func() { _ = closeBody() }()

	cmd := exec.CommandContext(r.Context(), h.gitBin, subcmd, "--stateless-rpc", gitDir)
	env := sanitizedGitEnv(gitProto)
	env = append(env, extraEnv...)
	cmd.Env = env

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		http.Error(w, "failed to prepare git stdin", http.StatusInternalServerError)
		return
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "failed to prepare git stdout", http.StatusInternalServerError)
		return
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		http.Error(w, fmt.Sprintf("failed to execute git-%s: %v", subcmd, err), http.StatusInternalServerError)
		return
	}

	var copyWG sync.WaitGroup
	copyWG.Add(1)
	go func() {
		defer copyWG.Done()
		defer func() { _ = stdinPipe.Close() }()
		_, _ = copyBuffer32K(stdinPipe, reqBody)
	}()

	w.Header().Set("Content-Type", fmt.Sprintf("application/x-git-%s-result", subcmd))
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	_, _ = copyBuffer32K(flushWriter{w: w}, stdoutPipe)
	copyWG.Wait()
	_ = cmd.Wait()
}

type gitAuthContext struct {
	actorKind       ActorKind
	operatorID      string
	agentIdentityID string
	tokenID         string
	tokenClaims     *domain.TokenClaims
	clientIP        string
	requestID       string
}

func (a *gitAuthContext) toPushSessionParams(repoID string) PushSessionParams {
	return PushSessionParams{
		RepoID:          repoID,
		ActorKind:       a.actorKind,
		OperatorID:      a.operatorID,
		AgentIdentityID: a.agentIdentityID,
		TokenID:         a.tokenID,
		TokenClaims:     a.tokenClaims,
		ClientIP:        a.clientIP,
		RequestID:       a.requestID,
	}
}

func (h *HTTPHandler) resolveAndAuthorize(w http.ResponseWriter, r *http.Request, service string) (*domain.Repository, *gitAuthContext, bool) {
	owner := strings.TrimSpace(chi.URLParam(r, "owner"))
	rawRepo := strings.TrimSpace(chi.URLParam(r, "repo"))
	repoName := strings.TrimSuffix(rawRepo, ".git")
	if owner == "" || repoName == "" || strings.Contains(owner, "..") || strings.Contains(repoName, "..") {
		http.Error(w, "invalid repository path", http.StatusBadRequest)
		return nil, nil, false
	}

	ctx := r.Context()
	clientIP := clientIPFromRemoteAddr(r.RemoteAddr)
	reqID := requestIDFromHTTP(r)

	repo, err := h.repos.GetRepositoryBySlug(ctx, owner, repoName)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			http.Error(w, "repository not found", http.StatusNotFound)
			return nil, nil, false
		}
		http.Error(w, "repository lookup failed", http.StatusInternalServerError)
		return nil, nil, false
	}

	isWrite := service == "git-receive-pack"
	rawAuth := strings.TrimSpace(r.Header.Get("Authorization"))
	if rawAuth == "" {
		if !isWrite && repo.Visibility == domain.VisibilityPublic {
			return repo, &gitAuthContext{
				actorKind: ActorKindHuman,
				clientIP:  clientIP,
				requestID: reqID,
			}, true
		}
		writeGitUnauthorized(w, "authentication required")
		return nil, nil, false
	}

	token, ok := extractGitHTTPToken(rawAuth)
	if !ok {
		writeGitUnauthorized(w, "invalid authorization header")
		return nil, nil, false
	}

	prefix, _, err := auth.ClassifyTokenPrefix(token)
	if err != nil {
		writeGitUnauthorized(w, "invalid credential format")
		return nil, nil, false
	}

	authOpts := auth.AuthOptions{
		ExpectedRepoID: repo.ID,
		ClientIP:       clientIP,
		RequestID:      reqID,
	}

	switch prefix {
	case domain.TokenPrefixAgentCapability:
		claims, err := h.tokens.AuthenticateAgentToken(ctx, token, authOpts)
		if err != nil {
			h.writeHTTPAuthError(w, err)
			return nil, nil, false
		}

		if !isWrite {
			if err := h.tokens.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
				Action:       auth.ActionReadRepo,
				TargetRepoID: repo.ID,
				ClientIP:     clientIP,
				RequestID:    reqID,
			}); err != nil {
				h.writeHTTPAuthError(w, err)
				return nil, nil, false
			}
		} else {
			if repo.IsArchived {
				http.Error(w, "repository is archived", http.StatusForbidden)
				return nil, nil, false
			}
			// Enforce live claim refresh, repo scoping, taint propagation, and write:changes scope.
			// Per-file path_globs, plan gate, history smuggling, and symlink checks run in pre-receive
			// once git-receive-pack unpacks objects into GIT_OBJECT_DIRECTORY quarantine.
			if err := h.tokens.AuthorizeToolOrAction(ctx, claims, auth.ActionAuthRequest{
				Action:        auth.ActionReadRepo,
				RequiredScope: domain.ScopeWriteChanges,
				TargetRepoID:  repo.ID,
				ClientIP:      clientIP,
				RequestID:     reqID,
			}); err != nil {
				h.writeHTTPAuthError(w, err)
				return nil, nil, false
			}
			if claims.TaintState == domain.TaintQuarantined {
				h.writeHTTPAuthError(w, fmt.Errorf("%w: quarantined token cannot push", domain.ErrTaintedForbidden))
				return nil, nil, false
			}
			if policy, policyErr := repo.Policy(); policyErr == nil && claims.IsTainted() && policy.RequireHITLUntaintBeforeWrite {
				h.writeHTTPAuthError(w, fmt.Errorf("%w: human untaint required before push", domain.ErrTaintedForbidden))
				return nil, nil, false
			}
		}

		return repo, &gitAuthContext{
			actorKind:       ActorKindAgent,
			operatorID:      claims.OperatorID,
			agentIdentityID: claims.AgentIdentityID,
			tokenID:         claims.TokenID,
			tokenClaims:     claims,
			clientIP:        clientIP,
			requestID:       reqID,
		}, true

	case domain.TokenPrefixHumanCLIPAT:
		user, claims, err := h.tokens.AuthenticateHumanPAT(ctx, token, authOpts)
		if err != nil {
			h.writeHTTPAuthError(w, err)
			return nil, nil, false
		}
		if !authorizeHumanAction(ctx, h.access, user, claims, repo, isWrite) {
			http.Error(w, "forbidden for repository action", http.StatusForbidden)
			return nil, nil, false
		}
		return repo, &gitAuthContext{
			actorKind:   ActorKindHuman,
			operatorID:  user.ID,
			tokenID:     claims.TokenID,
			tokenClaims: claims,
			clientIP:    clientIP,
			requestID:   reqID,
		}, true

	default:
		writeGitUnauthorized(w, "unsupported token prefix")
		return nil, nil, false
	}
}

func (h *HTTPHandler) writeHTTPAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrTokenInvalid),
		errors.Is(err, domain.ErrTokenExpired),
		errors.Is(err, domain.ErrTokenRevoked):
		writeGitUnauthorized(w, err.Error())
	case errors.Is(err, domain.ErrForbidden),
		errors.Is(err, domain.ErrTaintedForbidden),
		errors.Is(err, domain.ErrBudgetExceeded),
		errors.Is(err, domain.ErrPathDenied):
		http.Error(w, err.Error(), http.StatusForbidden)
	default:
		http.Error(w, err.Error(), http.StatusForbidden)
	}
}

func (h *HTTPHandler) verifiedRepoGitDir(w http.ResponseWriter, repoID string) (string, bool) {
	gitDir, err := repoGitDirPath(h.cfg, repoID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return "", false
	}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "repository storage not initialized", http.StatusNotFound)
			return "", false
		}
		http.Error(w, "repository storage unavailable", http.StatusInternalServerError)
		return "", false
	}
	return gitDir, true
}

func resolveRepoAccessStore(explicit domain.RepoAccessStore, repos domain.RepositoryStore) domain.RepoAccessStore {
	if explicit != nil {
		return explicit
	}
	if access, ok := repos.(domain.RepoAccessStore); ok {
		return access
	}
	return nil
}

func authorizeHumanAction(
	ctx context.Context,
	accessStore domain.RepoAccessStore,
	user *domain.User,
	claims *domain.TokenClaims,
	repo *domain.Repository,
	isWrite bool,
) bool {
	if user == nil || !user.IsActive || repo == nil {
		return false
	}
	if isWrite {
		if repo.IsArchived || user.Role == domain.UserRoleViewer {
			return false
		}
		if claims != nil && !claims.HasScope(domain.ScopeWriteChanges) {
			return false
		}
	} else {
		if claims != nil && !claims.HasScope(domain.ScopeReadRepo) {
			return false
		}
	}
	if claims != nil && claims.RepoID != "" && claims.RepoID != repo.ID {
		return false
	}

	// Global administrators and repository owners have read/write access (subject to archived/viewer/scope checks above).
	if user.Role == domain.UserRoleAdmin || repo.OwnerID == user.ID {
		return true
	}

	var effectivePerm domain.RepoPermission
	if accessStore != nil {
		perm, err := accessStore.GetEffectiveRepoPermission(ctx, repo.ID, user.ID)
		if err != nil {
			return false
		}
		effectivePerm = perm
	}

	switch repo.Visibility {
	case domain.VisibilityPrivate:
		if accessStore == nil {
			return false
		}
		if isWrite {
			return effectivePerm.AtLeast(domain.RepoPermissionWrite)
		}
		return effectivePerm.AtLeast(domain.RepoPermissionRead)

	case domain.VisibilityInternal:
		if isWrite {
			return effectivePerm.AtLeast(domain.RepoPermissionWrite)
		}
		return true

	case domain.VisibilityPublic:
		if isWrite {
			return effectivePerm.AtLeast(domain.RepoPermissionWrite)
		}
		return true

	default:
		// Fail closed on unrecognized visibility values.
		if accessStore == nil {
			return false
		}
		if isWrite {
			return effectivePerm.AtLeast(domain.RepoPermissionWrite)
		}
		return effectivePerm.AtLeast(domain.RepoPermissionRead)
	}
}

func extractGitHTTPToken(rawAuth string) (string, bool) {
	scheme, rest, found := strings.Cut(rawAuth, " ")
	if !found {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	switch strings.ToLower(scheme) {
	case "bearer":
		if rest == "" {
			return "", false
		}
		return rest, true
	case "basic":
		decoded, err := base64.StdEncoding.DecodeString(rest)
		if err != nil {
			return "", false
		}
		user, pass, hasColon := strings.Cut(string(decoded), ":")
		if !hasColon {
			return "", false
		}
		if strings.TrimSpace(pass) != "" {
			return strings.TrimSpace(pass), true
		}
		user = strings.TrimSpace(user)
		if strings.HasPrefix(user, string(domain.TokenPrefixAgentCapability)) ||
			strings.HasPrefix(user, string(domain.TokenPrefixHumanCLIPAT)) {
			return user, true
		}
		return "", false
	default:
		return "", false
	}
}

func writeGitUnauthorized(w http.ResponseWriter, msg string) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Verset Git"`)
	http.Error(w, msg, http.StatusUnauthorized)
}

func wrapOptionalGzipBody(r *http.Request) (io.Reader, func() error, error) {
	enc := strings.TrimSpace(r.Header.Get("Content-Encoding"))
	if strings.EqualFold(enc, "gzip") {
		gz, err := gzip.NewReader(r.Body)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid gzip request body: %w", err)
		}
		return gz, gz.Close, nil
	}
	return r.Body, func() error { return nil }, nil
}

func normalizeGitProtocol(raw string) (string, error) {
	val := strings.TrimSpace(raw)
	if val == "" {
		return "", nil
	}
	if !gitProtocolPattern.MatchString(val) {
		return "", fmt.Errorf("invalid Git-Protocol %q", val)
	}
	return val, nil
}

func resolveGitBinary(cfg *config.Config, override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return override, nil
	}
	bins, err := jjengine.ResolveBinaries(context.Background(), cfg)
	if err != nil {
		return "", fmt.Errorf("gitgw: resolve git binary: %w", err)
	}
	return bins.GitBin, nil
}

func repoGitDirPath(cfg *config.Config, repoID string) (string, error) {
	if repoID == "" || strings.ContainsAny(repoID, "/\\ \t\r\n") || strings.Contains(repoID, "..") {
		return "", fmt.Errorf("%w: invalid repo_id %q", domain.ErrInvalidInput, repoID)
	}
	return filepath.Join(cfg.ReposDir(), repoID, "repo.git"), nil
}

func sanitizedGitEnv(gitProtocol string) []string {
	rawEnv := os.Environ()
	out := make([]string, 0, len(rawEnv)+2)
	for _, entry := range rawEnv {
		k, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(k, "VERSET_") || k == "GIT_PROTOCOL" || k == "GIT_TERMINAL_PROMPT" {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "GIT_TERMINAL_PROMPT=0")
	if gitProtocol != "" {
		out = append(out, "GIT_PROTOCOL="+gitProtocol)
	}
	return out
}

func copyBuffer32K(dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, streamCopyBufSize)
	return io.CopyBuffer(dst, src, buf)
}

func clientIPFromRemoteAddr(remoteAddr string) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(remoteAddr))
	if err == nil {
		return host
	}
	return strings.TrimSpace(remoteAddr)
}

func requestIDFromHTTP(r *http.Request) string {
	if id := strings.TrimSpace(r.Header.Get("X-Request-Id")); id != "" {
		return id
	}
	return domain.MustNewID()
}

type flushWriter struct {
	w http.ResponseWriter
}

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}
