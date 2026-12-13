package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/lska367/verset/internal/api"
	"github.com/lska367/verset/internal/auth"
	"github.com/lska367/verset/internal/config"
	"github.com/lska367/verset/internal/context/repomap"
	"github.com/lska367/verset/internal/domain"
	"github.com/lska367/verset/internal/events"
	"github.com/lska367/verset/internal/hitl"
	vmcp "github.com/lska367/verset/internal/mcp"
	"github.com/lska367/verset/internal/store/sqlite"
	"github.com/lska367/verset/internal/vcs/gitgw"
	"github.com/lska367/verset/internal/vcs/jjengine"
	"github.com/lska367/verset/internal/vcs/mirror"
	"github.com/lska367/verset/internal/verify"
	"github.com/lska367/verset/web"
)

type server struct {
	cfg        *config.Config
	store      *sqlite.Store
	tokens     *auth.TokenService
	apiRouter  *api.Router
	mcpHandler http.Handler
	httpGW     *gitgw.HTTPHandler
	webHandler http.Handler
	logger     *slog.Logger
}

func runServe(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}

	pprofAddr, err := parsePprofListenAddr(os.Getenv("VERSET_PPROF_ADDR"))
	if err != nil {
		return err
	}

	cfg, store, err := openAndMigrateStore(ctx)
	if err != nil {
		return err
	}
	defer func() {
		_ = store.Close()
	}()

	logger := newLogger(cfg.LogLevel, stdout)

	blobs, err := sqlite.NewBlobStore(cfg.DataDir)
	if err != nil {
		return fmt.Errorf("init blob store: %w", err)
	}
	repomapSvc := repomap.NewService(cfg, store, blobs)

	exePath, _ := os.Executable()
	engine, err := jjengine.NewEngine(ctx, cfg, store,
		jjengine.WithHookBinary(exePath),
		jjengine.WithPostMutationHook(repomapSvc.RefreshAsync),
	)
	if err != nil {
		return fmt.Errorf("init jjengine: %w", err)
	}
	if err := engine.ReconcileOnStartup(ctx); err != nil {
		return fmt.Errorf("reconcile startup state: %w", err)
	}

	sigCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	hookSrv, err := gitgw.NewHookServer(cfg, engine, exePath)
	if err != nil {
		return fmt.Errorf("init hook server: %w", err)
	}
	hookSrv.SecretScanner = auth.ScanFirstSecret
	hookSrv.GlobalSecretScanEnabled = cfg.SecretScanEnabled
	hookSrv.Store = store
	if err := hookSrv.Start(sigCtx); err != nil {
		return fmt.Errorf("start hook server: %w", err)
	}
	defer func() {
		_ = hookSrv.Close()
	}()

	tokenSvc := auth.NewTokenServiceFromStore(store)
	sessionSvc := auth.NewSessionService(store, store, store, auth.SessionServiceConfig{
		TTL: time.Duration(cfg.SessionTTLSec) * time.Second,
	})

	attSigner, err := verify.LoadOrCreateAttestationSigner(cfg.EffectiveAttestationKeyPath())
	if err != nil {
		return fmt.Errorf("init attestation signer: %w", err)
	}

	verifyOrch := verify.NewOrchestrator(cfg, store, blobs, engine, nil,
		verify.WithTokenService(tokenSvc),
		verify.WithOrchestratorConfig(buildOrchestratorConfig(cfg, store, attSigner)),
	)
	defer func() {
		drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = verifyOrch.Shutdown(drainCtx)
	}()

	eventBroker := events.NewBroker()
	webhookDispatcher := events.NewDispatcher(store)
	eventSvc := events.NewService(store, eventBroker, webhookDispatcher)
	defer func() {
		eventSvc.Wait()
		eventBroker.Close()
	}()

	hitlSvc, err := hitl.NewService(hitl.Dependencies{
		Store:        store,
		Auth:         tokenSvc,
		Engine:       engine,
		Blobs:        blobs,
		Events:       eventSvc,
		StackRebaser: api.NewJJStackRebaser(engine),
		PatchApplier: engine,
		AttestationVerifier: hitl.AttestationVerifierFunc(func(envelope []byte) error {
			_, verifyErr := attSigner.VerifyDSSE(envelope)
			return verifyErr
		}),
		CodeOwners: engine,
		RepoPathResolver: func(repo *domain.Repository) string {
			if repo == nil {
				return ""
			}
			return repo.ID
		},
	})
	if err != nil {
		return fmt.Errorf("init hitl service: %w", err)
	}

	mcpSvc, err := newWiredMCPService(cfg, store, blobs, tokenSvc, engine, repomapSvc, verifyOrch)
	if err != nil {
		return fmt.Errorf("init mcp service: %w", err)
	}
	mcpHandler, err := vmcp.NewHTTPHandler(mcpSvc)
	if err != nil {
		return fmt.Errorf("init mcp http handler: %w", err)
	}

	syncer := mirror.NewSyncer(cfg, store, engine)
	metricsReg := api.NewMetricsRegistry()
	apiRouter, err := api.NewRouter(api.Dependencies{
		Config:            cfg,
		Store:             store,
		Blobs:             blobs,
		Engine:            engine,
		Tokens:            tokenSvc,
		HITL:              hitlSvc,
		Verify:            verifyOrch,
		Mirror:            syncer,
		Sessions:          sessionSvc,
		SessionService:    sessionSvc,
		Events:            eventSvc,
		RepoMap:           repomapSvc,
		AttestationSigner: attSigner,
		Metrics:           metricsReg,
	})
	if err != nil {
		return fmt.Errorf("init rest api router: %w", err)
	}

	gwDeps := gitgw.GatewayDeps{
		Config: cfg,
		Repos:  store,
		Access: store,
		Users:  store,
		Tokens: tokenSvc,
		Audits: store,
		Hooks:  hookSrv,
		GitBin: cfg.GitBin,
	}

	httpGW, err := gitgw.NewHTTPHandler(gwDeps)
	if err != nil {
		return fmt.Errorf("init smart http gateway: %w", err)
	}

	var sshSrv *gitgw.SSHServer
	sshAddr := strings.TrimSpace(cfg.SSHAddr)
	if sshAddr != "" && !strings.EqualFold(sshAddr, "disabled") && !strings.EqualFold(sshAddr, "none") {
		sshSrv, err = gitgw.NewSSHServer(gwDeps)
		if err != nil {
			return fmt.Errorf("init git ssh server: %w", err)
		}
		if err := sshSrv.Start(sigCtx); err != nil {
			return fmt.Errorf("start git ssh server: %w", err)
		}
		defer func() {
			_ = sshSrv.Close()
		}()
	}

	scheduler := mirror.NewScheduler(cfg, store, syncer,
		mirror.WithErrorHandler(func(repoID string, syncErr error) {
			logger.Warn("background mirror sync failed", "repo_id", repoID, "error", syncErr)
		}),
	)
	if err := scheduler.Start(sigCtx); err != nil {
		return fmt.Errorf("start mirror scheduler: %w", err)
	}
	defer func() {
		drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = scheduler.Stop(drainCtx)
	}()

	var (
		gcCancel context.CancelFunc
		gcWG     sync.WaitGroup
	)
	if cfg.BlobGCIntervalSec > 0 {
		var gcCtx context.Context
		gcCtx, gcCancel = context.WithCancel(sigCtx)
		gcInterval := time.Duration(cfg.BlobGCIntervalSec) * time.Second
		gcGrace := time.Duration(cfg.BlobGCGraceSec) * time.Second
		gcWG.Add(1)
		go func() {
			defer gcWG.Done()
			runBlobGCLoop(gcCtx, blobs, store, gcInterval, gcGrace, logger)
		}()
		defer func() {
			gcCancel()
			gcWG.Wait()
		}()
	}

	srv := &server{
		cfg:        cfg,
		store:      store,
		tokens:     tokenSvc,
		apiRouter:  apiRouter,
		mcpHandler: mcpHandler,
		httpGW:     httpGW,
		webHandler: web.Handler(),
		logger:     logger,
	}

	ln, err := net.Listen("tcp", cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", cfg.HTTPAddr, err)
	}

	reqBaseCtx, cancelReqBase := context.WithCancel(context.Background())
	defer cancelReqBase()

	var (
		pprofSrv   *http.Server
		pprofLn    net.Listener
		pprofErrCh chan error
	)
	if pprofAddr != "" {
		pprofSrv, pprofLn, err = newPprofServer(pprofAddr)
		if err != nil {
			_ = ln.Close()
			return fmt.Errorf("start pprof server on %s: %w", pprofAddr, err)
		}
		pprofSrv.BaseContext = func(net.Listener) context.Context { return reqBaseCtx }
		pprofErrCh = make(chan error, 1)
		go func() {
			if sErr := pprofSrv.Serve(pprofLn); sErr != nil && !errors.Is(sErr, http.ErrServerClosed) {
				pprofErrCh <- sErr
			}
			close(pprofErrCh)
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.routes(),
		BaseContext:       func(net.Listener) context.Context { return reqBaseCtx },
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		sshListenAddr := "disabled"
		if sshSrv != nil {
			sshListenAddr = sshSrv.Addr()
		}
		pprofListenAddr := "disabled"
		if pprofLn != nil {
			pprofListenAddr = pprofLn.Addr().String()
		}
		logger.Info("verset server listening",
			"http_addr", ln.Addr().String(),
			"ssh_addr", sshListenAddr,
			"pprof_addr", pprofListenAddr,
			"hook_sock", hookSrv.SocketPath(),
			"data_dir", cfg.DataDir,
			"git_version", engine.GitVersion(),
			"jj_version", engine.JJVersion(),
			"verify_runner", cfg.VerifyRunner,
		)
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	var serveErr error
	select {
	case err := <-errCh:
		serveErr = err
	case <-sigCtx.Done():
		logger.Info("shutting down verset server")
	}

	// Ordered graceful shutdown: pprof -> HTTP -> SSH -> Mirror Scheduler -> Verification Orchestrator -> Hook Server -> SQLite Store.
	// Give short in-flight requests a 1s drain window before canceling long-lived
	// streaming request contexts (e.g., MCP SSE or pprof profiles), use a 10s
	// HTTP shutdown budget (> Go net/http's 5-6s StateNew idle grace threshold
	// from Issue #22682), and isolate each subsystem's shutdown timeout so one
	// slow phase cannot starve downstream drain operations.
	const (
		streamDrainGrace         = 1 * time.Second
		httpShutdownTimeout      = 10 * time.Second
		subsystemShutdownTimeout = 5 * time.Second
	)
	graceTimer := time.AfterFunc(streamDrainGrace, cancelReqBase)
	defer graceTimer.Stop()

	var shutdownErrs []error
	if serveErr != nil {
		shutdownErrs = append(shutdownErrs, serveErr)
	}
	if pprofSrv != nil {
		pprofCtx, pprofCancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
		if err := pprofSrv.Shutdown(pprofCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			_ = pprofSrv.Close()
			shutdownErrs = append(shutdownErrs, fmt.Errorf("pprof shutdown: %w", err))
		}
		pprofCancel()
		if err := <-pprofErrCh; err != nil {
			shutdownErrs = append(shutdownErrs, fmt.Errorf("pprof serve: %w", err))
		}
	}
	httpCtx, httpCancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
	if err := httpServer.Shutdown(httpCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		_ = httpServer.Close()
		shutdownErrs = append(shutdownErrs, fmt.Errorf("http shutdown: %w", err))
	}
	httpCancel()
	if err := <-errCh; err != nil && serveErr == nil {
		shutdownErrs = append(shutdownErrs, err)
	}
	if sshSrv != nil {
		if err := sshSrv.Close(); err != nil {
			shutdownErrs = append(shutdownErrs, fmt.Errorf("ssh shutdown: %w", err))
		}
	}
	schedCtx, schedCancel := context.WithTimeout(context.Background(), subsystemShutdownTimeout)
	if err := scheduler.Stop(schedCtx); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("mirror scheduler shutdown: %w", err))
	}
	schedCancel()
	verifyCtx, verifyCancel := context.WithTimeout(context.Background(), subsystemShutdownTimeout)
	if err := verifyOrch.Shutdown(verifyCtx); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("verify orchestrator shutdown: %w", err))
	}
	verifyCancel()
	if gcCancel != nil {
		gcCancel()
		gcWG.Wait()
	}
	eventSvc.Wait()
	eventBroker.Close()
	if err := hookSrv.Close(); err != nil {
		shutdownErrs = append(shutdownErrs, fmt.Errorf("hook server shutdown: %w", err))
	}

	return errors.Join(shutdownErrs...)
}

func runBlobGCLoop(ctx context.Context, blobs *sqlite.BlobStore, store *sqlite.Store, interval, grace time.Duration, logger *slog.Logger) {
	if blobs == nil || store == nil || interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			gcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			deleted, err := blobs.GCUnreferencedBlobs(gcCtx, store, grace)
			cancel()
			if err != nil {
				if !errors.Is(err, context.Canceled) && logger != nil {
					logger.Warn("background blob gc failed", "error", err)
				}
				continue
			}
			if deleted > 0 && logger != nil {
				logger.Info("background blob gc reclaimed unreferenced blobs", "deleted", deleted)
			}
		}
	}
}

func (s *server) routes() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.Recoverer)
	if s.apiRouter != nil {
		s.apiRouter.Mount(r)
	}
	if s.mcpHandler != nil {
		r.Handle("/mcp", s.mcpHandler)
	}
	if s.httpGW != nil {
		s.httpGW.Mount(r)
	}
	if s.webHandler != nil {
		r.Handle("/*", s.webHandler)
		r.NotFound(s.webHandler.ServeHTTP)
	}
	return r
}

func parsePprofListenAddr(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	host, portStr, err := net.SplitHostPort(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid VERSET_PPROF_ADDR %q (must be loopback host:port): %w", trimmed, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 0 || port > 65535 {
		return "", fmt.Errorf("invalid VERSET_PPROF_ADDR port %q", portStr)
	}
	ip := net.ParseIP(host)
	if (ip == nil || !ip.IsLoopback()) && !strings.EqualFold(host, "localhost") {
		return "", fmt.Errorf("VERSET_PPROF_ADDR %q must bind to a loopback host (e.g. 127.0.0.1:6060 or [::1]:6060)", trimmed)
	}
	return trimmed, nil
}

func newPprofServer(addr string) (*http.Server, net.Listener, error) {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	return &http.Server{
		Addr:              ln.Addr().String(),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}, ln, nil
}

func newLogger(level string, w io.Writer) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lvl}))
}
