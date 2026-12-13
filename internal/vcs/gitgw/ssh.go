package gitgw

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/domain"
)

var (
	sshRepoSegmentPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

// SSHServer implements a lightweight Git SSH daemon backed by golang.org/x/crypto/ssh
// with Ed25519 host key management, SHA-256 fingerprint key lookup, and strict exec parsing.
type SSHServer struct {
	cfg         *config.Config
	repos       domain.RepositoryStore
	access      domain.RepoAccessStore
	users       domain.UserStore
	hooks       *HookServer
	gitBin      string
	hostKeyPath string
	hostSigner  ssh.Signer
	sshConfig   *ssh.ServerConfig

	mu       sync.Mutex
	listener net.Listener
	closed   bool
	wg       sync.WaitGroup
}

// NewSSHServer initializes host key material ($VERSET_DATA_DIR/ssh_host_ed25519_key by default)
// and builds the SSH protocol server.
func NewSSHServer(deps GatewayDeps) (*SSHServer, error) {
	if deps.Config == nil {
		return nil, fmt.Errorf("%w: nil config", domain.ErrInvalidInput)
	}
	if deps.Repos == nil {
		return nil, fmt.Errorf("%w: nil RepositoryStore", domain.ErrInvalidInput)
	}
	if deps.Users == nil {
		return nil, fmt.Errorf("%w: nil UserStore", domain.ErrInvalidInput)
	}
	if deps.Hooks == nil {
		return nil, fmt.Errorf("%w: nil HookServer", domain.ErrInvalidInput)
	}
	if err := deps.Config.EnsureDataDirs(); err != nil {
		return nil, fmt.Errorf("gitgw: ensure data dirs: %w", err)
	}
	gitBin, err := resolveGitBinary(deps.Config, deps.GitBin)
	if err != nil {
		return nil, err
	}

	hostKeyPath := strings.TrimSpace(deps.SSHHostKeyPath)
	if hostKeyPath == "" {
		hostKeyPath = filepath.Join(deps.Config.DataDir, "ssh_host_ed25519_key")
	}
	hostSigner, err := loadOrCreateEd25519HostKey(hostKeyPath)
	if err != nil {
		return nil, err
	}

	srv := &SSHServer{
		cfg:         deps.Config,
		repos:       deps.Repos,
		access:      resolveRepoAccessStore(deps.Access, deps.Repos),
		users:       deps.Users,
		hooks:       deps.Hooks,
		gitBin:      gitBin,
		hostKeyPath: hostKeyPath,
		hostSigner:  hostSigner,
	}

	sshCfg := &ssh.ServerConfig{
		NoClientAuth: false,
		MaxAuthTries: 6,
		PublicKeyCallback: func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			return srv.authenticatePublicKey(conn, key)
		},
	}
	sshCfg.AddHostKey(hostSigner)
	srv.sshConfig = sshCfg

	return srv, nil
}

// HostKeyPath returns the on-disk path of the server Ed25519 private key.
func (s *SSHServer) HostKeyPath() string {
	return s.hostKeyPath
}

// HostPublicKey returns the server's Ed25519 public key for client known_hosts verification.
func (s *SSHServer) HostPublicKey() ssh.PublicKey {
	return s.hostSigner.PublicKey()
}

// Addr returns the bound TCP address (for example "127.0.0.1:2222") once started, or "" before Start.
func (s *SSHServer) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

// Start binds Config.SSHAddr and serves incoming SSH Git connections asynchronously.
func (s *SSHServer) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.SSHAddr)
	if err != nil {
		return fmt.Errorf("gitgw: ssh listen %q: %w", s.cfg.SSHAddr, err)
	}
	return s.Serve(ctx, ln)
}

// Serve serves SSH Git connections on an already bound TCP listener asynchronously.
func (s *SSHServer) Serve(ctx context.Context, ln net.Listener) error {
	if ln == nil {
		return fmt.Errorf("%w: nil ssh listener", domain.ErrInvalidInput)
	}
	s.mu.Lock()
	if s.listener != nil {
		s.mu.Unlock()
		return errors.New("gitgw: ssh server already started")
	}
	if s.closed {
		s.mu.Unlock()
		return errors.New("gitgw: ssh server already closed")
	}
	s.listener = ln
	s.mu.Unlock()

	s.wg.Add(1)
	go s.acceptLoop(ctx, ln)
	return nil
}

// Close closes the SSH listener and waits for active accept/session goroutines to finish.
func (s *SSHServer) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.listener
	s.listener = nil
	s.mu.Unlock()

	var err error
	if ln != nil {
		if closeErr := ln.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			err = closeErr
		}
	}
	s.wg.Wait()
	return err
}

func (s *SSHServer) acceptLoop(ctx context.Context, ln net.Listener) {
	defer s.wg.Done()
	for {
		tcpConn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || ctx.Err() != nil {
				return
			}
			continue
		}
		s.wg.Add(1)
		go func(c net.Conn) {
			defer s.wg.Done()
			s.handleConn(ctx, c)
		}(tcpConn)
	}
}

func (s *SSHServer) authenticatePublicKey(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
	if key == nil {
		return nil, errors.New("missing public key")
	}
	if key.Type() == ssh.KeyAlgoDSA {
		return nil, errors.New("weak ssh-dss keys are prohibited")
	}

	fp := ssh.FingerprintSHA256(key)
	lookupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	user, err := s.users.GetUserBySSHKeyFingerprint(lookupCtx, fp)
	if err != nil || user == nil || !user.IsActive {
		return nil, errors.New("public key not recognized")
	}

	return &ssh.Permissions{
		Extensions: map[string]string{
			"user_id":     user.ID,
			"username":    user.Username,
			"fingerprint": fp,
		},
	}, nil
}

func (s *SSHServer) handleConn(ctx context.Context, rawConn net.Conn) {
	sshConn, chans, reqs, err := ssh.NewServerConn(rawConn, s.sshConfig)
	if err != nil {
		_ = rawConn.Close()
		return
	}
	defer func() { _ = sshConn.Close() }()

	// Reject all global requests (including tcpip-forward).
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for req := range reqs {
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}()

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.Prohibited, "only session channels are allowed")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		s.wg.Add(1)
		go func(channel ssh.Channel, requests <-chan *ssh.Request) {
			defer s.wg.Done()
			s.handleSession(ctx, sshConn, channel, requests)
		}(ch, chReqs)
	}
}

func (s *SSHServer) handleSession(ctx context.Context, conn *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()

	var gitProto string
	for req := range reqs {
		switch req.Type {
		case "env":
			var envReq struct {
				Name  string
				Value string
			}
			if err := ssh.Unmarshal(req.Payload, &envReq); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			if envReq.Name == "GIT_PROTOCOL" && gitProtocolPattern.MatchString(envReq.Value) {
				gitProto = envReq.Value
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
			}

		case "pty-req", "x11-req", "subsystem":
			if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "shell":
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
			_, _ = fmt.Fprintln(ch.Stderr(), "verset: interactive shell access is not permitted")
			_ = sendSSHExitStatus(ch, 1)
			return

		case "exec":
			var execReq struct {
				Command string
			}
			if err := ssh.Unmarshal(req.Payload, &execReq); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				_ = sendSSHExitStatus(ch, 1)
				return
			}
			service, owner, repoName, err := parseSSHGitCommand(execReq.Command)
			if err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				_, _ = fmt.Fprintf(ch.Stderr(), "verset: %v\n", err)
				_ = sendSSHExitStatus(ch, 1)
				return
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			code := s.executeGitService(ctx, conn, ch, service, owner, repoName, gitProto)
			_ = sendSSHExitStatus(ch, code)
			_ = ch.CloseWrite()
			return

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
}

func (s *SSHServer) executeGitService(
	ctx context.Context,
	conn *ssh.ServerConn,
	ch ssh.Channel,
	service, owner, repoName, gitProto string,
) uint32 {
	userID := ""
	if conn.Permissions != nil {
		userID = conn.Permissions.Extensions["user_id"]
	}
	if userID == "" {
		_, _ = fmt.Fprintln(ch.Stderr(), "fatal: missing SSH identity")
		return 1
	}

	user, err := s.users.GetUserByID(ctx, userID)
	if err != nil || !user.IsActive {
		_, _ = fmt.Fprintln(ch.Stderr(), "fatal: account is unavailable")
		return 1
	}

	repo, err := s.repos.GetRepositoryBySlug(ctx, owner, repoName)
	if err != nil {
		if errors.Is(err, domain.ErrNotFound) {
			_, _ = fmt.Fprintf(ch.Stderr(), "fatal: repository '%s/%s' not found\n", owner, repoName)
			return 1
		}
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: repository lookup error: %v\n", err)
		return 1
	}

	isWrite := service == "git-receive-pack"
	if !authorizeHumanAction(ctx, s.access, user, nil, repo, isWrite) {
		_, _ = fmt.Fprintln(ch.Stderr(), "fatal: permission denied for repository operation")
		return 1
	}

	gitDir, err := repoGitDirPath(s.cfg, repo.ID)
	if err != nil {
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: %v\n", err)
		return 1
	}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: repository '%s/%s' is not initialized\n", owner, repoName)
		return 1
	}

	subcmd := strings.TrimPrefix(service, "git-")
	cmd := exec.CommandContext(ctx, s.gitBin, subcmd, gitDir)
	env := sanitizedGitEnv(gitProto)
	if isWrite {
		pushTxID, hookEnv := s.hooks.RegisterPushSession(PushSessionParams{
			RepoID:     repo.ID,
			ActorKind:  ActorKindHuman,
			OperatorID: user.ID,
			ClientIP:   clientIPFromRemoteAddr(conn.RemoteAddr().String()),
			RequestID:  domain.MustNewID(),
		})
		defer s.hooks.ReleasePushSession(pushTxID)
		env = append(env, hookEnv...)
	}
	cmd.Env = env

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: failed to attach git stdin: %v\n", err)
		return 1
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: failed to attach git stdout: %v\n", err)
		return 1
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: failed to attach git stderr: %v\n", err)
		return 1
	}

	if err := cmd.Start(); err != nil {
		_, _ = fmt.Fprintf(ch.Stderr(), "fatal: failed to start git %s: %v\n", subcmd, err)
		return 1
	}

	go func() {
		defer func() { _ = stdinPipe.Close() }()
		_, _ = copyBuffer32K(stdinPipe, ch)
	}()

	var outWG sync.WaitGroup
	outWG.Add(2)
	go func() {
		defer outWG.Done()
		_, _ = copyBuffer32K(ch, stdoutPipe)
	}()
	go func() {
		defer outWG.Done()
		_, _ = copyBuffer32K(ch.Stderr(), stderrPipe)
	}()

	outWG.Wait()
	if err := cmd.Wait(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() > 0 {
			return uint32(exitErr.ExitCode())
		}
		return 1
	}
	return 0
}

func sendSSHExitStatus(ch ssh.Channel, code uint32) error {
	payload := ssh.Marshal(struct {
		Status uint32
	}{Status: code})
	_, err := ch.SendRequest("exit-status", false, payload)
	return err
}

func parseSSHGitCommand(raw string) (service, owner, repoName string, err error) {
	trimmed := strings.TrimSpace(raw)
	fields := strings.Fields(trimmed)
	if len(fields) != 2 {
		return "", "", "", errors.New("unsupported SSH exec command")
	}
	service = fields[0]
	if service != "git-upload-pack" && service != "git-receive-pack" {
		return "", "", "", fmt.Errorf("forbidden git service %q", service)
	}

	target := fields[1]
	if strings.ContainsAny(target, "\r\n\x00$`|&;<>(){}*?!~\\\"") {
		return "", "", "", errors.New("illegal characters in repository path")
	}
	if strings.HasPrefix(target, "'") || strings.HasSuffix(target, "'") {
		if len(target) < 2 || !strings.HasPrefix(target, "'") || !strings.HasSuffix(target, "'") {
			return "", "", "", errors.New("unbalanced quotes in repository path")
		}
		target = target[1 : len(target)-1]
		if strings.ContainsRune(target, '\'') {
			return "", "", "", errors.New("unexpected single quote in repository path")
		}
	}
	target = strings.TrimPrefix(target, "/")
	owner, rawRepo, hasSlash := strings.Cut(target, "/")
	if !hasSlash || owner == "" || rawRepo == "" || strings.ContainsRune(rawRepo, '/') {
		return "", "", "", errors.New("repository path must have form <owner>/<repo>[.git]")
	}

	repoName = strings.TrimSuffix(rawRepo, ".git")
	if !isSafeRepoSegment(owner) || !isSafeRepoSegment(repoName) {
		return "", "", "", errors.New("invalid repository owner or name")
	}
	return service, owner, repoName, nil
}

func isSafeRepoSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.Contains(s, "..") {
		return false
	}
	return sshRepoSegmentPattern.MatchString(s)
}

func loadOrCreateEd25519HostKey(path string) (ssh.Signer, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return nil, fmt.Errorf("gitgw: create ssh host key dir: %w", err)
	}

	pemBytes, err := os.ReadFile(path)
	if err == nil {
		if chmodErr := os.Chmod(path, 0o600); chmodErr != nil {
			return nil, fmt.Errorf("gitgw: enforce 0600 on host key %q: %w", path, chmodErr)
		}
		signer, parseErr := ssh.ParsePrivateKey(pemBytes)
		if parseErr != nil {
			return nil, fmt.Errorf("gitgw: parse ssh host key %q: %w", path, parseErr)
		}
		if signer.PublicKey().Type() != ssh.KeyAlgoED25519 {
			return nil, fmt.Errorf("gitgw: ssh host key %q must be Ed25519, got %s", path, signer.PublicKey().Type())
		}
		return signer, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("gitgw: read ssh host key %q: %w", path, err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("gitgw: generate Ed25519 host key: %w", err)
	}
	pemBlock, err := ssh.MarshalPrivateKey(priv, "verset-ssh-host-key")
	if err != nil {
		return nil, fmt.Errorf("gitgw: marshal Ed25519 host key: %w", err)
	}
	encoded := pem.EncodeToMemory(pemBlock)

	tmpPath := fmt.Sprintf("%s.tmp.%d", path, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, encoded, 0o600); err != nil {
		return nil, fmt.Errorf("gitgw: write temporary ssh host key: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("gitgw: chmod temporary ssh host key: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("gitgw: persist ssh host key %q: %w", path, err)
	}

	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("gitgw: create signer from Ed25519 host key: %w", err)
	}
	return signer, nil
}
