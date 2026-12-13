package gitgw

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/vcs/jjengine"
)

const (
	// EnvHookBin points Git server hooks to the verset binary handling `internal-hook`.
	EnvHookBin = "VERSET_HOOK_BIN"
	// EnvHookSock passes the control-plane Unix socket path ($VERSET_DATA_DIR/tmp/control.sock).
	EnvHookSock = "VERSET_HOOK_SOCK"
	// EnvRepoID identifies the target repository UUIDv7 during push hook execution.
	EnvRepoID = "VERSET_REPO_ID"
	// EnvActorKind identifies the authenticated push actor ("human" | "agent").
	EnvActorKind = "VERSET_ACTOR_KIND"
	// EnvOperatorID identifies the supervising or acting human user UUIDv7.
	EnvOperatorID = "VERSET_OPERATOR_ID"
	// EnvAgentID identifies the agent identity UUIDv7 when ActorKind is "agent".
	EnvAgentID = "VERSET_AGENT_ID"
	// EnvTokenID identifies the capability token or PAT UUIDv7 when authenticated by token.
	EnvTokenID = "VERSET_TOKEN_ID"
	// EnvPushTxID uniquely binds a git-receive-pack process to a PushLease session.
	EnvPushTxID = "VERSET_PUSH_TX_ID"
)

// ActorKind distinguishes human users from AI agent sessions in hook environments.
type ActorKind string

const (
	ActorKindHuman ActorKind = "human"
	ActorKindAgent ActorKind = "agent"
)

// PushSessionParams binds trusted gateway auth context to an ephemeral git-receive-pack invocation.
type PushSessionParams struct {
	RepoID          string
	ActorKind       ActorKind
	OperatorID      string
	AgentIdentityID string
	TokenID         string
	TokenClaims     *domain.TokenClaims
	ClientIP        string
	RequestID       string
}

type pushSession struct {
	mu             sync.Mutex
	pushTxID       string
	repoID         string
	actorKind      ActorKind
	operatorID     string
	agentID        string
	tokenID        string
	tokenClaims    *domain.TokenClaims
	clientIP       *string
	requestID      *string
	lease          *jjengine.PushLease
	preUpdates     []jjengine.RefUpdate
	pushOptions    map[string]string
	hasNonProcRefs bool
	procSeen       bool
	procUpdates    []jjengine.RefUpdate
	leaseReleased  bool
	aborted        bool
	committed      bool
}

type hookRPCRequest struct {
	Hook          string               `json:"hook"`
	PushTxID      string               `json:"push_tx_id"`
	RepoID        string               `json:"repo_id"`
	QuarantineDir string               `json:"quarantine_dir,omitempty"`
	AlternateDirs string               `json:"alternate_dirs,omitempty"`
	Updates       []jjengine.RefUpdate `json:"updates,omitempty"`
	PushOptions   map[string]string    `json:"push_options,omitempty"`
}

type hookRPCResponse struct {
	OK          bool                `json:"ok"`
	Error       string              `json:"error,omitempty"`
	StdoutLines []string            `json:"stdout_lines,omitempty"`
	StderrLines []string            `json:"stderr_lines,omitempty"`
	ProcResults []ProcReceiveResult `json:"proc_results,omitempty"`
}

// HookServer serves hook RPC calls over $VERSET_DATA_DIR/tmp/control.sock and coordinates
// PushLease transactions across pre-receive, proc-receive, and post-receive.
type HookServer struct {
	// SecretScanner optionally overrides the built-in secret scanner invoked during pre-receive
	// when repository/global push secret scanning is enabled.
	SecretScanner func(content []byte, path string) (ruleID string, preview string, found bool)
	// GlobalSecretScanEnabled controls the global default for repository push secret scanning
	// (initialized from cfg.SecretScanEnabled).
	GlobalSecretScanEnabled bool
	// Store optionally supplies a domain.Store for immutable release tag checks, repository policy
	// lookup, and security audit logging. Automatically discovered from engine when nil.
	Store domain.Store

	cfg      *config.Config
	sockPath string
	hookBin  string
	gitBin   string
	engine   jjengine.Engine

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	wg       sync.WaitGroup

	sessMu   sync.RWMutex
	sessions map[string]*pushSession
}

type engineStoreProvider interface {
	Store() domain.Store
}

type engineGitBinProvider interface {
	GitBin() string
}

// NewHookServer constructs a HookServer targeting $VERSET_DATA_DIR/tmp/control.sock.
func NewHookServer(cfg *config.Config, engine jjengine.Engine, hookBin string) (*HookServer, error) {
	if cfg == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if engine == nil {
		return nil, fmt.Errorf("%w: nil jjengine", domain.ErrInvalidInput)
	}
	if err := cfg.EnsureDataDirs(); err != nil {
		return nil, fmt.Errorf("gitgw: ensure data dirs: %w", err)
	}

	var discoveredStore domain.Store
	if sp, ok := engine.(engineStoreProvider); ok {
		discoveredStore = sp.Store()
	}
	gitBin := ""
	if gp, ok := engine.(engineGitBinProvider); ok {
		gitBin = gp.GitBin()
	}
	if strings.TrimSpace(gitBin) == "" {
		if resolved, err := resolveGitBinary(cfg, ""); err == nil {
			gitBin = resolved
		} else if strings.TrimSpace(cfg.GitBin) != "" {
			gitBin = cfg.GitBin
		} else {
			gitBin = config.DefaultGitBin
		}
	}

	sockPath := filepath.Join(cfg.TmpDir(), "control.sock")
	return &HookServer{
		GlobalSecretScanEnabled: cfg.SecretScanEnabled,
		Store:                   discoveredStore,
		cfg:                     cfg,
		sockPath:                sockPath,
		hookBin:                 resolveExecHookBin(hookBin),
		gitBin:                  gitBin,
		engine:                  engine,
		sessions:                make(map[string]*pushSession),
	}, nil
}

// SocketPath returns the Unix socket filesystem path used by hooks.
func (s *HookServer) SocketPath() string {
	return s.sockPath
}

// HookBin returns the executable path injected as VERSET_HOOK_BIN.
func (s *HookServer) HookBin() string {
	return s.hookBin
}

// Start cleans up any stale control.sock, binds the Unix listener with 0600 permissions,
// and begins serving hook RPC requests asynchronously.
func (s *HookServer) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return nil
	}
	if s.closed {
		return errors.New("gitgw: hook server already closed")
	}

	if err := os.MkdirAll(filepath.Dir(s.sockPath), 0o750); err != nil {
		return fmt.Errorf("gitgw: create hook sock dir: %w", err)
	}
	if info, err := os.Lstat(s.sockPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return fmt.Errorf("gitgw: refusing to remove non-socket file at %q", s.sockPath)
		}
		if err := os.Remove(s.sockPath); err != nil {
			return fmt.Errorf("gitgw: remove stale hook socket %q: %w", s.sockPath, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gitgw: stat hook socket %q: %w", s.sockPath, err)
	}

	ln, err := net.Listen("unix", s.sockPath)
	if err != nil {
		return fmt.Errorf("gitgw: listen unix %q: %w", s.sockPath, err)
	}
	if err := os.Chmod(s.sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(s.sockPath)
		return fmt.Errorf("gitgw: chmod hook socket 0600 %q: %w", s.sockPath, err)
	}

	s.listener = ln
	s.wg.Add(1)
	go s.acceptLoop(ctx, ln)
	return nil
}

// Close stops accepting new connections, removes control.sock, and aborts any unfinished push leases.
func (s *HookServer) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.listener
	s.listener = nil
	s.mu.Unlock()

	var errs []error
	if ln != nil {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			errs = append(errs, err)
		}
	}
	s.wg.Wait()

	if err := os.Remove(s.sockPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}

	s.sessMu.Lock()
	leftovers := make([]string, 0, len(s.sessions))
	for txID := range s.sessions {
		leftovers = append(leftovers, txID)
	}
	s.sessMu.Unlock()
	for _, txID := range leftovers {
		s.ReleasePushSession(txID)
	}

	return errors.Join(errs...)
}

func (s *HookServer) acceptLoop(ctx context.Context, ln net.Listener) {
	defer s.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			continue
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.serveConn(ctx, c)
		}(conn)
	}
}

func (s *HookServer) serveConn(ctx context.Context, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))

	var req hookRPCRequest
	dec := json.NewDecoder(io.LimitReader(conn, 16*1024*1024))
	if err := dec.Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(hookRPCResponse{
			OK:    false,
			Error: fmt.Sprintf("invalid hook rpc request: %v", err),
		})
		return
	}

	resp := s.dispatchHook(ctx, &req)
	_ = json.NewEncoder(conn).Encode(resp)
}

// RegisterPushSession creates a fresh tracked session for an upcoming git-receive-pack invocation
// and returns the generated pushTxID alongside sanitized hook environment variables.
func (s *HookServer) RegisterPushSession(params PushSessionParams) (pushTxID string, hookEnv []string) {
	pushTxID = domain.MustNewID()
	var clientIP, reqID *string
	if strings.TrimSpace(params.ClientIP) != "" {
		v := strings.TrimSpace(params.ClientIP)
		clientIP = &v
	}
	if strings.TrimSpace(params.RequestID) != "" {
		v := strings.TrimSpace(params.RequestID)
		reqID = &v
	}

	sess := &pushSession{
		pushTxID:    pushTxID,
		repoID:      params.RepoID,
		actorKind:   params.ActorKind,
		operatorID:  params.OperatorID,
		agentID:     params.AgentIdentityID,
		tokenID:     params.TokenID,
		tokenClaims: cloneTokenClaims(params.TokenClaims),
		clientIP:    clientIP,
		requestID:   reqID,
		pushOptions: make(map[string]string),
	}

	s.sessMu.Lock()
	s.sessions[pushTxID] = sess
	s.sessMu.Unlock()

	env := []string{
		EnvHookBin + "=" + s.hookBin,
		EnvHookSock + "=" + s.sockPath,
		EnvRepoID + "=" + params.RepoID,
		EnvActorKind + "=" + string(params.ActorKind),
		EnvOperatorID + "=" + params.OperatorID,
		EnvAgentID + "=" + params.AgentIdentityID,
		EnvTokenID + "=" + params.TokenID,
		EnvPushTxID + "=" + pushTxID,
		"GIT_TERMINAL_PROMPT=0",
	}
	return pushTxID, env
}

// ReleasePushSession ensures any un-committed PushLease is aborted and removes the session entry.
// It is safe to call from `defer` even after successful hooks or client disconnects.
func (s *HookServer) ReleasePushSession(pushTxID string) {
	if pushTxID == "" {
		return
	}
	s.sessMu.Lock()
	sess, ok := s.sessions[pushTxID]
	if ok {
		delete(s.sessions, pushTxID)
	}
	s.sessMu.Unlock()
	if !ok || sess == nil {
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.lease != nil && !sess.leaseReleased {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.engine.AbortPushLease(cleanupCtx, sess.lease.PushTxID)
		sess.leaseReleased = true
		sess.aborted = true
	}
}

func (s *HookServer) lookupSession(pushTxID, repoID string) (*pushSession, error) {
	if strings.TrimSpace(pushTxID) == "" {
		return nil, errors.New("missing VERSET_PUSH_TX_ID")
	}
	s.sessMu.RLock()
	sess, ok := s.sessions[pushTxID]
	s.sessMu.RUnlock()
	if !ok || sess == nil {
		return nil, fmt.Errorf("unknown or expired push session %s", pushTxID)
	}
	if repoID != "" && sess.repoID != repoID {
		return nil, fmt.Errorf("push session %s repository mismatch", pushTxID)
	}
	return sess, nil
}

func (s *HookServer) dispatchHook(ctx context.Context, req *hookRPCRequest) hookRPCResponse {
	sess, err := s.lookupSession(req.PushTxID, req.RepoID)
	if err != nil {
		return hookRPCResponse{
			OK:          false,
			Error:       err.Error(),
			StderrLines: []string{"verset: " + err.Error()},
		}
	}

	switch req.Hook {
	case "pre-receive":
		return s.handlePreReceive(ctx, sess, req)
	case "proc-receive":
		return s.handleProcReceive(ctx, sess, req)
	case "post-receive":
		return s.handlePostReceive(ctx, sess, req)
	default:
		msg := fmt.Sprintf("unsupported hook %q", req.Hook)
		return hookRPCResponse{OK: false, Error: msg, StderrLines: []string{"verset: " + msg}}
	}
}

func (s *HookServer) handlePreReceive(ctx context.Context, sess *pushSession, req *hookRPCRequest) hookRPCResponse {
	if len(req.Updates) == 0 {
		return hookRPCResponse{OK: true}
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	if sess.aborted || sess.committed || sess.lease != nil {
		msg := "push session already terminated or active"
		return hookRPCResponse{OK: false, Error: msg, StderrLines: []string{"verset: " + msg}}
	}
	if sess.tokenClaims != nil && sess.tokenClaims.TaintState == domain.TaintQuarantined {
		msg := "quarantined agent session cannot push"
		return hookRPCResponse{OK: false, Error: msg, StderrLines: []string{"verset: " + msg}}
	}

	// Scan quarantined push objects for leaked secrets before acquiring the exclusive
	// repository write lock (quarantine directory is isolated per git-receive-pack process).
	if err := s.scanPushSecrets(ctx, sess, req); err != nil {
		return hookRPCResponse{
			OK:          false,
			Error:       err.Error(),
			StderrLines: []string{fmt.Sprintf("verset: pre-receive rejected: %v", err)},
		}
	}

	mergedOpts := make(map[string]string, len(req.PushOptions))
	for k, v := range req.PushOptions {
		mergedOpts[k] = v
	}

	var agentIDPtr *string
	if sess.agentID != "" {
		id := sess.agentID
		agentIDPtr = &id
	}

	leaseReq := jjengine.PushLeaseRequest{
		RepoID:          sess.repoID,
		OperatorID:      sess.operatorID,
		AgentIdentityID: agentIDPtr,
		TokenClaims:     cloneTokenClaims(sess.tokenClaims),
		PushOptions:     mergedOpts,
		QuarantineDir:   req.QuarantineDir,
		AlternateDirs:   req.AlternateDirs,
		ClientIP:        sess.clientIP,
		RequestID:       sess.requestID,
	}

	lease, err := s.engine.BeginPushLease(ctx, leaseReq)
	if err != nil {
		return hookRPCResponse{
			OK:          false,
			Error:       err.Error(),
			StderrLines: []string{fmt.Sprintf("verset: unable to acquire push lock: %v", err)},
		}
	}

	sess.lease = lease
	sess.preUpdates = slices.Clone(req.Updates)
	sess.pushOptions = mergedOpts
	sess.hasNonProcRefs = containsNonProcRefs(req.Updates)

	abortPreReceive := func(err error) hookRPCResponse {
		abortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.engine.AbortPushLease(abortCtx, lease.PushTxID)
		cancel()
		sess.leaseReleased = true
		sess.aborted = true
		return hookRPCResponse{
			OK:          false,
			Error:       err.Error(),
			StderrLines: []string{fmt.Sprintf("verset: pre-receive rejected: %v", err)},
		}
	}

	if err := s.engine.ValidatePushObjects(ctx, lease, req.Updates); err != nil {
		return abortPreReceive(err)
	}

	if err := s.checkImmutableReleaseTags(ctx, sess, req.Updates); err != nil {
		return abortPreReceive(err)
	}

	return hookRPCResponse{OK: true}
}

func (s *HookServer) handleProcReceive(ctx context.Context, sess *pushSession, req *hookRPCRequest) hookRPCResponse {
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if sess.aborted || sess.lease == nil {
		reason := "push lease not active"
		return hookRPCResponse{
			OK:          false,
			Error:       reason,
			StderrLines: []string{"verset: " + reason},
			ProcResults: rejectAllProcResults(req.Updates, reason),
		}
	}
	if len(req.Updates) == 0 {
		return hookRPCResponse{OK: true}
	}

	for k, v := range req.PushOptions {
		sess.pushOptions[k] = v
		if sess.lease.PushOptions == nil {
			sess.lease.PushOptions = make(map[string]string)
		}
		sess.lease.PushOptions[k] = v
	}

	// Mixed push (standard heads/tags + refs/for/...): hold the lease until post-receive
	// so all updated refs commit together inside a single PushLease transaction.
	if sess.hasNonProcRefs {
		sess.procSeen = true
		sess.procUpdates = slices.Clone(req.Updates)
		results := make([]ProcReceiveResult, 0, len(req.Updates))
		for _, upd := range req.Updates {
			results = append(results, ProcReceiveResult{
				OK:      true,
				OrigRef: upd.RefName,
			})
		}
		return hookRPCResponse{OK: true, ProcResults: results}
	}

	// Pure AGit push: commit inside proc-receive so we return refs/verset/stacks/<id> immediately.
	// CommitPushLease unconditionally releases the lock via defer.
	res, err := s.engine.CommitPushLease(ctx, sess.lease, req.Updates)
	sess.leaseReleased = true
	sess.committed = true
	if err != nil {
		return hookRPCResponse{
			OK:          false,
			Error:       err.Error(),
			StderrLines: []string{fmt.Sprintf("verset: agit commit failed: %v", err)},
			ProcResults: rejectAllProcResults(req.Updates, err.Error()),
		}
	}

	results := make([]ProcReceiveResult, 0, len(req.Updates))
	for i, upd := range req.Updates {
		resItem := ProcReceiveResult{
			OK:      true,
			OrigRef: upd.RefName,
		}
		if st := matchImportedStack(upd, i, res.Stacks); st != nil {
			if st.ExportRef != "" {
				resItem.NewRefName = st.ExportRef
			}
			if upd.NewOID != "" && upd.NewOID != jjengine.ZeroOID {
				resItem.NewOID = upd.NewOID
			}
		}
		results = append(results, resItem)
	}

	return hookRPCResponse{
		OK:          true,
		ProcResults: results,
		StderrLines: formatImportStderr(res),
	}
}

func (s *HookServer) handlePostReceive(ctx context.Context, sess *pushSession, req *hookRPCRequest) hookRPCResponse {
	sess.mu.Lock()
	defer sess.mu.Unlock()

	if sess.committed || sess.aborted {
		// Pure AGit push already committed inside proc-receive, or pre-receive aborted.
		return hookRPCResponse{OK: true}
	}
	if sess.lease == nil {
		return hookRPCResponse{OK: true}
	}

	finalUpdates := mergeRefUpdates(req.Updates, sess.procUpdates)
	if len(finalUpdates) == 0 {
		abortCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = s.engine.AbortPushLease(abortCtx, sess.lease.PushTxID)
		cancel()
		sess.leaseReleased = true
		sess.aborted = true
		return hookRPCResponse{OK: true}
	}

	res, err := s.engine.CommitPushLease(ctx, sess.lease, finalUpdates)
	sess.leaseReleased = true
	sess.committed = true
	if err != nil {
		return hookRPCResponse{
			OK:          false,
			Error:       err.Error(),
			StderrLines: []string{fmt.Sprintf("verset: post-receive failed: %v", err)},
		}
	}

	return hookRPCResponse{
		OK:          true,
		StderrLines: formatImportStderr(res),
	}
}

func containsNonProcRefs(updates []jjengine.RefUpdate) bool {
	for _, u := range updates {
		if !strings.HasPrefix(u.RefName, "refs/for/") {
			return true
		}
	}
	return false
}

func mergeRefUpdates(primary, extra []jjengine.RefUpdate) []jjengine.RefUpdate {
	seen := make(map[string]struct{}, len(primary)+len(extra))
	out := make([]jjengine.RefUpdate, 0, len(primary)+len(extra))
	add := func(u jjengine.RefUpdate) {
		key := u.OldOID + "\x00" + u.NewOID + "\x00" + u.RefName
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, u)
	}
	for _, u := range primary {
		add(u)
	}
	for _, u := range extra {
		add(u)
	}
	return out
}

func rejectAllProcResults(updates []jjengine.RefUpdate, reason string) []ProcReceiveResult {
	out := make([]ProcReceiveResult, 0, len(updates))
	for _, u := range updates {
		out = append(out, ProcReceiveResult{
			OK:          false,
			OrigRef:     u.RefName,
			ErrorReason: reason,
		})
	}
	return out
}

func matchImportedStack(upd jjengine.RefUpdate, idx int, stacks []jjengine.ImportedStack) *jjengine.ImportedStack {
	for i := range stacks {
		if stacks[i].SourceRef == upd.RefName {
			return &stacks[i]
		}
	}
	if idx >= 0 && idx < len(stacks) {
		return &stacks[idx]
	}
	return nil
}

func formatImportStderr(res *jjengine.ImportResult) []string {
	if res == nil || len(res.Stacks) == 0 {
		return nil
	}
	seenURL := make(map[string]struct{}, len(res.Stacks))
	var lines []string
	for _, st := range res.Stacks {
		if st.ReviewURL == "" {
			continue
		}
		if _, dup := seenURL[st.ReviewURL]; dup {
			continue
		}
		seenURL[st.ReviewURL] = struct{}{}
		title := ""
		if st.Stack != nil && st.Stack.Title != "" {
			title = " (" + st.Stack.Title + ")"
		}
		lines = append(lines, fmt.Sprintf("verset: review stack%s -> %s", title, st.ReviewURL))
	}
	return lines
}

func cloneTokenClaims(c *domain.TokenClaims) *domain.TokenClaims {
	if c == nil {
		return nil
	}
	cp := *c
	cp.Scopes = slices.Clone(c.Scopes)
	cp.PathGlobs = slices.Clone(c.PathGlobs)
	cp.DenyPathGlobs = slices.Clone(c.DenyPathGlobs)
	cp.AllowedBranches = slices.Clone(c.AllowedBranches)
	if c.IntentID != nil {
		v := *c.IntentID
		cp.IntentID = &v
	}
	if c.MaxTokenBudget != nil {
		v := *c.MaxTokenBudget
		cp.MaxTokenBudget = &v
	}
	if c.MaxCostUSD != nil {
		v := *c.MaxCostUSD
		cp.MaxCostUSD = &v
	}
	if c.MaxVerificationRuns != nil {
		v := *c.MaxVerificationRuns
		cp.MaxVerificationRuns = &v
	}
	return &cp
}

// RunInternalHook executes the client side of a Git server-side hook (`verset internal-hook <hookName>`)
// by relaying ref updates and proc-receive pkt-lines over $VERSET_HOOK_SOCK to HookServer.
func RunInternalHook(ctx context.Context, hookName string, _ []string, stdin io.Reader, stdout, stderr io.Writer) error {
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = io.Discard
	}
	sockPath := strings.TrimSpace(os.Getenv(EnvHookSock))
	if sockPath == "" {
		err := fmt.Errorf("gitgw: %s is not set", EnvHookSock)
		_, _ = fmt.Fprintln(stderr, err.Error())
		return err
	}
	pushTxID := strings.TrimSpace(os.Getenv(EnvPushTxID))
	repoID := strings.TrimSpace(os.Getenv(EnvRepoID))

	switch hookName {
	case "pre-receive":
		updates, err := parseHookRefUpdates(stdin)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: %v\n", err)
			return err
		}
		if len(updates) == 0 {
			return nil
		}
		req := hookRPCRequest{
			Hook:          "pre-receive",
			PushTxID:      pushTxID,
			RepoID:        repoID,
			QuarantineDir: os.Getenv("GIT_OBJECT_DIRECTORY"),
			AlternateDirs: os.Getenv("GIT_ALTERNATE_OBJECT_DIRECTORIES"),
			Updates:       updates,
			PushOptions:   parseGitPushOptionsFromEnv(os.Getenv),
		}
		resp, err := callHookRPC(ctx, sockPath, &req)
		writeHookLines(stdout, resp.StdoutLines)
		writeHookLines(stderr, resp.StderrLines)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: hook rpc failed: %v\n", err)
			return err
		}
		if !resp.OK {
			if len(resp.StderrLines) == 0 && resp.Error != "" {
				_, _ = fmt.Fprintf(stderr, "verset: %s\n", resp.Error)
			}
			return errors.New(resp.Error)
		}
		return nil

	case "proc-receive":
		br := bufio.NewReader(stdin)
		clientCaps, err := ReadProcReceiveVersion(br)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: %v\n", err)
			return err
		}
		negotiated := NegotiateProcReceiveFeatures(clientCaps)
		if err := WriteProcReceiveVersion(stdout, negotiated); err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: %v\n", err)
			return err
		}
		updates, pushOpts, err := ReadProcReceiveCommands(br, slices.Contains(negotiated, "push-options"))
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: %v\n", err)
			return err
		}
		req := hookRPCRequest{
			Hook:        "proc-receive",
			PushTxID:    pushTxID,
			RepoID:      repoID,
			Updates:     updates,
			PushOptions: pushOpts,
		}
		resp, err := callHookRPC(ctx, sockPath, &req)
		if err != nil {
			_ = WriteProcReceiveResults(stdout, rejectAllProcResults(updates, err.Error()))
			_, _ = fmt.Fprintf(stderr, "verset: proc-receive rpc failed: %v\n", err)
			return err
		}
		writeHookLines(stderr, resp.StderrLines)
		results := resp.ProcResults
		if len(results) == 0 && len(updates) > 0 && !resp.OK {
			results = rejectAllProcResults(updates, resp.Error)
		}
		if err := WriteProcReceiveResults(stdout, results); err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: write proc-receive results: %v\n", err)
			return err
		}
		return nil

	case "post-receive":
		updates, err := parseHookRefUpdates(stdin)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: %v\n", err)
			return err
		}
		req := hookRPCRequest{
			Hook:     "post-receive",
			PushTxID: pushTxID,
			RepoID:   repoID,
			Updates:  updates,
		}
		resp, err := callHookRPC(ctx, sockPath, &req)
		writeHookLines(stdout, resp.StdoutLines)
		writeHookLines(stderr, resp.StderrLines)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "verset: hook rpc failed: %v\n", err)
			return err
		}
		if !resp.OK {
			if len(resp.StderrLines) == 0 && resp.Error != "" {
				_, _ = fmt.Fprintf(stderr, "verset: %s\n", resp.Error)
			}
			return errors.New(resp.Error)
		}
		return nil

	default:
		err := fmt.Errorf("gitgw: unknown hook %q", hookName)
		_, _ = fmt.Fprintln(stderr, err.Error())
		return err
	}
}

func callHookRPC(ctx context.Context, sockPath string, req *hookRPCRequest) (hookRPCResponse, error) {
	var resp hookRPCResponse
	dialer := net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return resp, fmt.Errorf("dial %s: %w", sockPath, err)
	}
	defer func() { _ = conn.Close() }()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(2 * time.Minute))
	}

	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return resp, fmt.Errorf("encode hook rpc: %w", err)
	}
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		return resp, fmt.Errorf("decode hook rpc: %w", err)
	}
	return resp, nil
}

func writeHookLines(w io.Writer, lines []string) {
	for _, line := range lines {
		_, _ = fmt.Fprintln(w, line)
	}
}

const maxSecretScanBlobBytes = 2 * 1024 * 1024 // 2 MiB per-blob scan cap

type hookSecretRule struct {
	id string
	re *regexp.Regexp
}

var defaultHookSecretRules = []hookSecretRule{
	{id: "aws-access-key-id", re: regexp.MustCompile(`\b((?:AKIA|ASIA)[0-9A-Z]{16})\b`)},
	{id: "github-token", re: regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9_]{36,}|github_pat_[A-Za-z0-9_]{22,})\b`)},
	{id: "verset-token", re: regexp.MustCompile(`\b(vs[pc]_[A-Za-z0-9_-]{24,})\b`)},
	{id: "anthropic-api-key", re: regexp.MustCompile(`\b(sk-ant-[A-Za-z0-9_-]{20,})\b`)},
	{id: "openai-api-key", re: regexp.MustCompile(`\b(sk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{32,})\b`)},
	{id: "private-key-pem", re: regexp.MustCompile(`(-----BEGIN (?:RSA |EC |DSA |OPENSSH |PGP )?PRIVATE KEY-----)`)},
	{id: "slack-token", re: regexp.MustCompile(`\b(xox[baprs]-[0-9A-Za-z-]{10,})\b`)},
	{id: "stripe-live-key", re: regexp.MustCompile(`\b([sr]k_live_[0-9A-Za-z]{20,})\b`)},
	{id: "google-api-key", re: regexp.MustCompile(`\b(AIza[0-9A-Za-z_-]{35})\b`)},
}

func (s *HookServer) resolveStore() domain.Store {
	if s.Store != nil {
		return s.Store
	}
	if sp, ok := s.engine.(engineStoreProvider); ok {
		return sp.Store()
	}
	return nil
}

func (s *HookServer) recordHookSecurityDeny(ctx context.Context, sess *pushSession, eventType string, meta map[string]any) {
	st := s.resolveStore()
	if st == nil || sess == nil {
		return
	}
	metaJSON := "{}"
	if b, err := json.Marshal(meta); err == nil {
		metaJSON = string(b)
	}
	var actorUserID, actorAgentID, tokenID *string
	if sess.operatorID != "" {
		v := sess.operatorID
		actorUserID = &v
	}
	if sess.agentID != "" {
		v := sess.agentID
		actorAgentID = &v
	}
	if sess.tokenID != "" {
		v := sess.tokenID
		tokenID = &v
	}
	repoID := sess.repoID
	ev := domain.AuditEvent{
		ID:                domain.MustNewID(),
		RepoID:            &repoID,
		ActorUserID:       actorUserID,
		ActorAgentID:      actorAgentID,
		CapabilityTokenID: tokenID,
		EventType:         eventType,
		Severity:          domain.AuditSeveritySecurityBlock,
		ResourceType:      "repository",
		ResourceID:        &repoID,
		Outcome:           domain.AuditOutcomeDenied,
		ClientIP:          sess.clientIP,
		RequestID:         sess.requestID,
		MetadataJSON:      metaJSON,
		CreatedAt:         domain.NowUTC(),
	}
	if err := st.AppendAuditEvent(ctx, &ev); err != nil && ev.CapabilityTokenID != nil {
		ev.CapabilityTokenID = nil
		_ = st.AppendAuditEvent(ctx, &ev)
	}
}

func (s *HookServer) checkImmutableReleaseTags(ctx context.Context, sess *pushSession, updates []jjengine.RefUpdate) error {
	st := s.resolveStore()
	if st == nil {
		return nil
	}
	relStore, ok := st.(domain.ReleaseStore)
	if !ok || relStore == nil {
		return nil
	}
	for _, upd := range updates {
		if !strings.HasPrefix(upd.RefName, "refs/tags/") {
			continue
		}
		tagName := strings.TrimPrefix(upd.RefName, "refs/tags/")
		if tagName == "" {
			continue
		}
		locked, err := relStore.IsTagLockedImmutable(ctx, sess.repoID, tagName)
		if err != nil {
			return fmt.Errorf("check immutable release lock for tag %q: %w", tagName, err)
		}
		if locked {
			s.recordHookSecurityDeny(ctx, sess, "vcs.push_immutable_tag_denied", map[string]any{
				"tag_name": tagName,
				"ref_name": upd.RefName,
				"old_oid":  upd.OldOID,
				"new_oid":  upd.NewOID,
			})
			return fmt.Errorf("%w: tag %q is locked by an immutable release and cannot be modified or deleted", domain.ErrReleaseImmutable, tagName)
		}
	}
	return nil
}

func (s *HookServer) scanPushSecrets(ctx context.Context, sess *pushSession, req *hookRPCRequest) error {
	policy := domain.DefaultRepoPolicy()
	if st := s.resolveStore(); st != nil {
		if repo, err := st.GetRepositoryByID(ctx, sess.repoID); err == nil && repo != nil {
			if parsed, pErr := repo.Policy(); pErr == nil {
				policy = parsed
			}
		}
	}
	if !policy.EffectiveSecretScanPush(s.GlobalSecretScanEnabled) {
		return nil
	}

	newOIDs := make([]string, 0, len(req.Updates))
	seenOID := make(map[string]struct{}, len(req.Updates))
	for _, upd := range req.Updates {
		if upd.NewOID == "" || upd.NewOID == jjengine.ZeroOID {
			continue
		}
		if _, dup := seenOID[upd.NewOID]; !dup {
			seenOID[upd.NewOID] = struct{}{}
			newOIDs = append(newOIDs, upd.NewOID)
		}
	}
	if len(newOIDs) == 0 {
		return nil
	}

	gitDir, err := repoGitDirPath(s.cfg, sess.repoID)
	if err != nil {
		return err
	}
	qEnv := buildQuarantineHookGitEnv(gitDir, req.QuarantineDir, req.AlternateDirs)

	// Single git invocation collects all newly introduced commits and their raw file/blob changes.
	logArgs := make([]string, 0, 12+len(newOIDs))
	logArgs = append(logArgs, "log", "--format=%x00COMMIT %H%x00", "--raw", "--no-abbrev", "-r", "--first-parent", "--root", "--no-renames", "-z")
	logArgs = append(logArgs, newOIDs...)
	logArgs = append(logArgs, "--not", "--all")

	rawOut, err := s.runHookGit(ctx, qEnv, logArgs...)
	if err != nil {
		// Fallback when a push mixes a non-commit tag object: filter to commit-peelable OIDs.
		commitOIDs := make([]string, 0, len(newOIDs))
		for _, oid := range newOIDs {
			if out, rErr := s.runHookGit(ctx, qEnv, "rev-parse", "--verify", "--quiet", oid+"^{commit}"); rErr == nil {
				if c := strings.TrimSpace(string(out)); c != "" {
					commitOIDs = append(commitOIDs, c)
				}
			}
		}
		if len(commitOIDs) == 0 {
			return nil
		}
		fallbackArgs := make([]string, 0, 12+len(commitOIDs))
		fallbackArgs = append(fallbackArgs, "log", "--format=%x00COMMIT %H%x00", "--raw", "--no-abbrev", "-r", "--first-parent", "--root", "--no-renames", "-z")
		fallbackArgs = append(fallbackArgs, commitOIDs...)
		fallbackArgs = append(fallbackArgs, "--not", "--all")
		rawOut, err = s.runHookGit(ctx, qEnv, fallbackArgs...)
		if err != nil {
			return fmt.Errorf("secret scan git log: %w", err)
		}
	}
	if len(rawOut) == 0 {
		return nil
	}

	entries, err := parseHookLogRawDiffZ(rawOut)
	if err != nil {
		return err
	}

	type blobRef struct {
		commitSHA string
		entry     hookRawDiffEntry
	}
	uniqueBlobs := make([]string, 0, len(entries))
	blobRefs := make(map[string]blobRef, len(entries))
	for _, item := range entries {
		e := item.entry
		if strings.HasPrefix(e.Status, "D") {
			continue
		}
		if e.NewMode == "120000" || e.NewMode == "160000" {
			continue
		}
		if e.NewBlob == "" || e.NewBlob == jjengine.ZeroOID {
			continue
		}
		if _, exists := blobRefs[e.NewBlob]; !exists {
			blobRefs[e.NewBlob] = blobRef{commitSHA: item.commitSHA, entry: e}
			uniqueBlobs = append(uniqueBlobs, e.NewBlob)
		}
	}
	if len(uniqueBlobs) == 0 {
		return nil
	}

	// Single git cat-file --batch invocation streams all candidate blobs with bounded memory.
	blobs, err := s.readQuarantineBlobsBatch(ctx, qEnv, uniqueBlobs, maxSecretScanBlobBytes)
	if err != nil {
		return fmt.Errorf("secret scan cat-file batch: %w", err)
	}

	for _, blobSHA := range uniqueBlobs {
		content := blobs[blobSHA]
		if len(content) == 0 || isLikelyBinaryBytes(content) {
			continue
		}
		ref := blobRefs[blobSHA]
		ruleID, preview, lineNo, found := s.scanContentForSecret(content, ref.entry.DstPath)
		if !found {
			continue
		}

		// For modified files, avoid false-blocking edits to unrelated lines when the exact
		// finding already existed in OldBlob and no newly added lines introduce a secret.
		if ref.entry.OldBlob != "" && ref.entry.OldBlob != jjengine.ZeroOID {
			addedBytes, diffErr := s.extractAddedDiffLines(ctx, qEnv, ref.entry.OldBlob, ref.entry.NewBlob)
			if diffErr == nil {
				if addRule, addPrev, _, addFound := s.scanContentForSecret(addedBytes, ref.entry.DstPath); addFound {
					ruleID = addRule
					preview = addPrev
				} else if oldMap, oldErr := s.readQuarantineBlobsBatch(ctx, qEnv, []string{ref.entry.OldBlob}, maxSecretScanBlobBytes); oldErr == nil {
					oldRule, oldPrev, _, oldFound := s.scanContentForSecret(oldMap[ref.entry.OldBlob], ref.entry.DstPath)
					if oldFound && oldRule == ruleID && oldPrev == preview {
						continue
					}
				}
			}
		}

		s.recordHookSecurityDeny(ctx, sess, "vcs.push_secret_detected", map[string]any{
			"commit_sha": ref.commitSHA,
			"path":       ref.entry.DstPath,
			"rule_id":    ruleID,
			"line":       lineNo,
			"preview":    preview,
		})
		if lineNo > 0 {
			return fmt.Errorf("%w: rule=%s path=%s line=%d preview=%s", domain.ErrSecretDetected, ruleID, ref.entry.DstPath, lineNo, preview)
		}
		return fmt.Errorf("%w: rule=%s path=%s preview=%s", domain.ErrSecretDetected, ruleID, ref.entry.DstPath, preview)
	}
	return nil
}

func (s *HookServer) scanContentForSecret(content []byte, filePath string) (ruleID, preview string, lineNo int, found bool) {
	if s.SecretScanner != nil {
		r, p, ok := s.SecretScanner(content, filePath)
		if !ok {
			return "", "", 0, false
		}
		if strings.TrimSpace(r) == "" {
			r = "custom-secret"
		}
		if strings.TrimSpace(p) == "" {
			p = "****"
		}
		return r, p, 0, true
	}
	return defaultScanSecret(content, filePath)
}

func defaultScanSecret(content []byte, filePath string) (ruleID, preview string, lineNo int, found bool) {
	if len(content) == 0 || isLikelyBinaryBytes(content) {
		return "", "", 0, false
	}
	normPath := strings.TrimPrefix(filepath.ToSlash(filePath), "./")
	if strings.HasPrefix(normPath, ".git/") {
		return "", "", 0, false
	}

	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), maxSecretScanBlobBytes+1024)
	curLine := 0
	for sc.Scan() {
		curLine++
		line := sc.Text()
		for _, rule := range defaultHookSecretRules {
			matches := rule.re.FindAllStringSubmatch(line, -1)
			for _, m := range matches {
				if len(m) < 2 {
					continue
				}
				token := m[1]
				if isSecretPlaceholder(token) {
					continue
				}
				return rule.id, redactSecretPreview(token), curLine, true
			}
		}
	}
	return "", "", 0, false
}

func isSecretPlaceholder(token string) bool {
	upper := strings.ToUpper(token)
	for _, marker := range []string{"EXAMPLE", "DUMMY", "REDACTED", "PLACEHOLDER", "YOUR_KEY", "FAKE", "XXXX"} {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

func redactSecretPreview(match string) string {
	if strings.HasPrefix(match, "-----BEGIN ") {
		prefix := match
		if len(prefix) > 27 {
			prefix = prefix[:27]
		}
		return prefix + "...[REDACTED]"
	}
	if len(match) <= 4 {
		return "****"
	}
	keep := 4
	if idx := strings.IndexByte(match, '_'); idx > 0 && idx < 10 {
		keep = idx + 1
	}
	if keep > len(match)-2 {
		keep = 4
	}
	return match[:keep] + "****"
}

func isLikelyBinaryBytes(data []byte) bool {
	limit := min(len(data), 8192)
	return bytes.IndexByte(data[:limit], 0) >= 0
}

func buildQuarantineHookGitEnv(gitDir, quarantineDir, alternateDirs string) []string {
	var env []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "GIT_DIR", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_TERMINAL_PROMPT", "LC_ALL":
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "LC_ALL=C", "GIT_DIR="+gitDir)
	if strings.TrimSpace(quarantineDir) != "" {
		env = append(env, "GIT_OBJECT_DIRECTORY="+quarantineDir)
		alt := strings.TrimSpace(alternateDirs)
		if alt == "" {
			alt = filepath.Join(gitDir, "objects")
		}
		env = append(env, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+alt)
	}
	return env
}

func (s *HookServer) runHookGit(ctx context.Context, env []string, args ...string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

type hookRawDiffEntry struct {
	OldMode string
	NewMode string
	OldBlob string
	NewBlob string
	Status  string
	SrcPath string
	DstPath string
}

type hookLogDiffItem struct {
	commitSHA string
	entry     hookRawDiffEntry
}

func parseHookLogRawDiffZ(raw []byte) ([]hookLogDiffItem, error) {
	parts := bytes.Split(raw, []byte{0})
	var items []hookLogDiffItem
	curCommit := ""
	for i := 0; i < len(parts); i++ {
		tok := bytes.TrimLeft(parts[i], "\r\n")
		if len(tok) == 0 {
			continue
		}
		if bytes.HasPrefix(tok, []byte("COMMIT ")) {
			curCommit = strings.TrimSpace(string(tok[len("COMMIT "):]))
			continue
		}
		if tok[0] != ':' {
			continue
		}
		fields := strings.Fields(string(tok[1:]))
		if len(fields) < 5 {
			return nil, fmt.Errorf("unexpected git log --raw header %q", string(tok))
		}
		status := fields[4]
		entry := hookRawDiffEntry{
			OldMode: fields[0],
			NewMode: fields[1],
			OldBlob: fields[2],
			NewBlob: fields[3],
			Status:  status,
		}
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			if i+2 >= len(parts) {
				return nil, errors.New("truncated rename record in git log --raw")
			}
			entry.SrcPath = string(parts[i+1])
			entry.DstPath = string(parts[i+2])
			i += 2
		} else {
			if i+1 >= len(parts) {
				return nil, errors.New("truncated path record in git log --raw")
			}
			entry.DstPath = string(parts[i+1])
			i++
		}
		items = append(items, hookLogDiffItem{commitSHA: curCommit, entry: entry})
	}
	return items, nil
}

func (s *HookServer) readQuarantineBlobsBatch(ctx context.Context, qEnv []string, blobSHAs []string, maxBytes int64) (map[string][]byte, error) {
	result := make(map[string][]byte, len(blobSHAs))
	if len(blobSHAs) == 0 {
		return result, nil
	}

	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	var stdinBuf bytes.Buffer
	for _, sha := range blobSHAs {
		stdinBuf.WriteString(sha)
		stdinBuf.WriteByte('\n')
	}

	cmd := exec.CommandContext(cctx, s.gitBin, "cat-file", "--batch")
	cmd.Env = qEnv
	cmd.Stdin = &stdinBuf
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	br := bufio.NewReaderSize(stdout, 64*1024)
	for _, reqSHA := range blobSHAs {
		headerLine, err := br.ReadString('\n')
		if err != nil {
			_ = cmd.Wait()
			return nil, fmt.Errorf("read cat-file batch header: %w", err)
		}
		header := strings.TrimRight(headerLine, "\r\n")
		fields := strings.Fields(header)
		if len(fields) < 2 {
			continue
		}
		if fields[1] == "missing" {
			continue
		}
		if len(fields) < 3 {
			continue
		}
		objType := fields[1]
		sizeVal, pErr := strconv.ParseInt(fields[2], 10, 64)
		if pErr != nil || sizeVal < 0 {
			continue
		}
		if objType != "blob" || sizeVal == 0 {
			if _, dErr := io.CopyN(io.Discard, br, sizeVal+1); dErr != nil {
				_ = cmd.Wait()
				return nil, dErr
			}
			continue
		}

		readLen := min(sizeVal, maxBytes)
		buf := make([]byte, readLen)
		if _, rErr := io.ReadFull(br, buf); rErr != nil {
			_ = cmd.Wait()
			return nil, rErr
		}
		// Drain any unread remainder plus the trailing LF delimiter emitted by git cat-file --batch.
		if remain := (sizeVal - readLen) + 1; remain > 0 {
			if _, dErr := io.CopyN(io.Discard, br, remain); dErr != nil {
				_ = cmd.Wait()
				return nil, dErr
			}
		}
		result[reqSHA] = buf
	}

	if err := cmd.Wait(); err != nil {
		return nil, fmt.Errorf("git cat-file --batch: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return result, nil
}

func (s *HookServer) extractAddedDiffLines(ctx context.Context, qEnv []string, oldBlob, newBlob string) ([]byte, error) {
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.gitBin, "diff", "--no-color", "--no-ext-diff", "-U0", oldBlob, newBlob)
	cmd.Env = qEnv
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var added bytes.Buffer
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 64*1024), maxSecretScanBlobBytes+1024)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "+++") {
			continue
		}
		if strings.HasPrefix(line, "+") {
			added.WriteString(line[1:])
			added.WriteByte('\n')
		}
	}
	return added.Bytes(), nil
}
