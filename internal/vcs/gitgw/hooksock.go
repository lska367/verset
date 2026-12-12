package gitgw

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
	"github.com/verset-dev/verset/internal/vcs/jjengine"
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
	sockPath string
	hookBin  string
	engine   jjengine.Engine

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	wg       sync.WaitGroup

	sessMu   sync.RWMutex
	sessions map[string]*pushSession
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
	sockPath := filepath.Join(cfg.TmpDir(), "control.sock")
	return &HookServer{
		sockPath: sockPath,
		hookBin:  resolveExecHookBin(hookBin),
		engine:   engine,
		sessions: make(map[string]*pushSession),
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

	if err := s.engine.ValidatePushObjects(ctx, lease, req.Updates); err != nil {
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
