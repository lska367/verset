package mirror

import (
	"context"
	"errors"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/verset-dev/verset/internal/config"
	"github.com/verset-dev/verset/internal/domain"
)

const (
	defaultTickInterval   = 10 * time.Second
	defaultMaxConcurrency = 4
	defaultJitterFraction = 0.10
)

// SchedulerOption configures optional Scheduler behavior.
type SchedulerOption func(*Scheduler)

// WithTickInterval sets how often the scheduler scans repositories for due mirror syncs.
func WithTickInterval(d time.Duration) SchedulerOption {
	return func(s *Scheduler) {
		if d > 0 {
			s.tickInterval = d
		}
	}
}

// WithMaxConcurrency bounds the number of concurrent background mirror fetches.
func WithMaxConcurrency(n int) SchedulerOption {
	return func(s *Scheduler) {
		if n > 0 {
			s.maxConcurrency = n
		}
	}
}

// WithJitterFraction sets the relative timing jitter applied to periodic intervals (e.g. 0.10 = +/-10%).
func WithJitterFraction(f float64) SchedulerOption {
	return func(s *Scheduler) {
		if f >= 0 && f < 1 {
			s.jitterFraction = f
		}
	}
}

// WithNowFunc overrides time.Now for deterministic scheduling tests.
func WithNowFunc(fn func() time.Time) SchedulerOption {
	return func(s *Scheduler) {
		if fn != nil {
			s.nowFn = fn
		}
	}
}

// WithErrorHandler registers a callback invoked when a scheduled mirror sync fails.
func WithErrorHandler(fn func(repoID string, err error)) SchedulerOption {
	return func(s *Scheduler) {
		s.onError = fn
	}
}

type dueEntry struct {
	lastSyncedRaw string
	dueAt         time.Time
}

// Scheduler periodically synchronizes mirror-enabled repositories according to their
// configured interval (or cfg.MirrorDefaultInterval), deduplicates overlapping per-repo
// work, and supports manual/webhook triggers via TriggerSync.
type Scheduler struct {
	cfg            *config.Config
	store          domain.Store
	syncer         *Syncer
	tickInterval   time.Duration
	maxConcurrency int
	jitterFraction float64
	nowFn          func() time.Time
	onError        func(repoID string, err error)

	sem chan struct{}

	mu         sync.Mutex
	running    bool
	cancel     context.CancelFunc
	loopDone   chan struct{}
	active     map[string]struct{}
	dueCache   map[string]dueEntry
	wg         sync.WaitGroup
}

// NewScheduler constructs a background mirror Scheduler.
func NewScheduler(cfg *config.Config, store domain.Store, syncer *Syncer, opts ...SchedulerOption) *Scheduler {
	s := &Scheduler{
		cfg:            cfg,
		store:          store,
		syncer:         syncer,
		tickInterval:   defaultTickInterval,
		maxConcurrency: defaultMaxConcurrency,
		jitterFraction: defaultJitterFraction,
		nowFn:          time.Now,
		active:         make(map[string]struct{}),
		dueCache:       make(map[string]dueEntry),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.sem = make(chan struct{}, s.maxConcurrency)
	return s
}

// Start launches the background polling loop in a goroutine until ctx is canceled or Stop is called.
func (s *Scheduler) Start(ctx context.Context) error {
	if s.cfg == nil || s.store == nil || s.syncer == nil {
		return errors.New("mirror: scheduler missing required dependencies")
	}
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	loopDone := make(chan struct{})
	s.running = true
	s.cancel = cancel
	s.loopDone = loopDone
	s.mu.Unlock()

	go func() {
		defer close(loopDone)
		ticker := time.NewTicker(s.tickInterval)
		defer ticker.Stop()

		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				s.runTick(runCtx)
			}
		}
	}()
	return nil
}

// Stop stops scheduling new mirror runs and waits for active sync workers to exit or stopCtx to expire.
func (s *Scheduler) Stop(stopCtx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return nil
	}
	cancel := s.cancel
	loopDone := s.loopDone
	s.running = false
	s.cancel = nil
	s.loopDone = nil
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	allDone := make(chan struct{})
	go func() {
		if loopDone != nil {
			<-loopDone
		}
		s.wg.Wait()
		close(allDone)
	}()

	select {
	case <-allDone:
		return nil
	case <-stopCtx.Done():
		return stopCtx.Err()
	}
}

// Run blocks executing the scheduler loop until ctx is canceled, then waits gracefully for active workers.
func (s *Scheduler) Run(ctx context.Context) error {
	if err := s.Start(ctx); err != nil {
		return err
	}
	<-ctx.Done()
	drainCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.Stop(drainCtx)
}

// TriggerSync executes an immediate single-flight mirror synchronization (for manual CLI/API or webhook triggers).
func (s *Scheduler) TriggerSync(ctx context.Context, repoID string) (*SyncResult, error) {
	if s.syncer == nil {
		return nil, errors.New("mirror: nil syncer")
	}
	res, err := s.syncer.SyncRepo(ctx, repoID)
	// Refresh cached next due time if repository exists.
	if err == nil || errors.Is(err, context.Canceled) == false {
		if repo, rErr := s.store.GetRepositoryByID(ctx, repoID); rErr == nil && repo != nil {
			s.recordNextDueAfterSync(repo)
		}
	}
	return res, err
}

func (s *Scheduler) runTick(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}

	cursor := ""
	now := s.nowFn().UTC()
	for {
		repos, next, err := s.store.ListRepositories(ctx, cursor, 100)
		if err != nil {
			if ctx.Err() == nil && s.onError != nil {
				s.onError("", err)
			}
			return
		}
		for _, repo := range repos {
			if ctx.Err() != nil {
				return
			}
			if !s.isRepoDue(now, &repo) {
				continue
			}
			if !s.tryBeginRepo(repo.ID) {
				// Single-flight skip: overlapping sync already active for this repo.
				continue
			}

			// Acquire worker semaphore without blocking tick indefinitely on shutdown.
			select {
			case s.sem <- struct{}{}:
			case <-ctx.Done():
				s.endRepo(repo.ID)
				return
			default:
				// Concurrency slots currently saturated; skip this repo until next tick.
				s.endRepo(repo.ID)
				continue
			}

			s.wg.Add(1)
			go func(r domain.Repository) {
				defer func() {
					<-s.sem
					s.endRepo(r.ID)
					s.wg.Done()
				}()
				_, syncErr := s.syncer.SyncRepo(ctx, r.ID)
				if ctx.Err() != nil {
					return
				}
				if latest, gErr := s.store.GetRepositoryByID(ctx, r.ID); gErr == nil && latest != nil {
					s.recordNextDueAfterSync(latest)
				} else {
					s.recordFallbackNextDue(&r)
				}
				if syncErr != nil && ctx.Err() == nil && s.onError != nil {
					s.onError(r.ID, syncErr)
				}
			}(repo)
		}
		if next == "" {
			break
		}
		cursor = next
	}
}

func (s *Scheduler) tryBeginRepo(repoID string) bool {
	if s.syncer.IsInFlight(repoID) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.active[repoID]; busy {
		return false
	}
	s.active[repoID] = struct{}{}
	return true
}

func (s *Scheduler) endRepo(repoID string) {
	s.mu.Lock()
	delete(s.active, repoID)
	s.mu.Unlock()
}

func (s *Scheduler) effectiveInterval(repo *domain.Repository) time.Duration {
	if repo.MirrorIntervalSec > 0 {
		return time.Duration(repo.MirrorIntervalSec) * time.Second
	}
	return s.cfg.MirrorDefaultInterval
}

func (s *Scheduler) isRepoDue(now time.Time, repo *domain.Repository) bool {
	if !repo.MirrorEnabled || repo.IsArchived {
		return false
	}
	if repo.MirrorUpstreamURL == nil || strings.TrimSpace(*repo.MirrorUpstreamURL) == "" {
		return false
	}
	interval := s.effectiveInterval(repo)
	if interval <= 0 {
		return false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, busy := s.active[repo.ID]; busy || s.syncer.IsInFlight(repo.ID) {
		return false
	}

	rawSynced := ""
	if repo.MirrorLastSyncedAt != nil {
		rawSynced = strings.TrimSpace(*repo.MirrorLastSyncedAt)
	}
	if rawSynced == "" {
		if entry, ok := s.dueCache[repo.ID]; ok && entry.lastSyncedRaw == "" {
			return !now.Before(entry.dueAt)
		}
		return true
	}

	if entry, ok := s.dueCache[repo.ID]; ok && entry.lastSyncedRaw == rawSynced {
		return !now.Before(entry.dueAt)
	}

	parsed, err := time.Parse(time.RFC3339Nano, rawSynced)
	if err != nil {
		return true
	}
	dueAt := parsed.Add(s.jitteredDuration(interval))
	s.dueCache[repo.ID] = dueEntry{
		lastSyncedRaw: rawSynced,
		dueAt:         dueAt,
	}
	return !now.Before(dueAt)
}

func (s *Scheduler) recordNextDueAfterSync(repo *domain.Repository) {
	interval := s.effectiveInterval(repo)
	if interval <= 0 {
		return
	}
	now := s.nowFn().UTC()
	rawSynced := ""
	base := now
	if repo.MirrorLastSyncedAt != nil && strings.TrimSpace(*repo.MirrorLastSyncedAt) != "" {
		rawSynced = strings.TrimSpace(*repo.MirrorLastSyncedAt)
		if parsed, err := time.Parse(time.RFC3339Nano, rawSynced); err == nil {
			base = parsed
		}
	}
	s.mu.Lock()
	s.dueCache[repo.ID] = dueEntry{
		lastSyncedRaw: rawSynced,
		dueAt:         base.Add(s.jitteredDuration(interval)),
	}
	s.mu.Unlock()
}

func (s *Scheduler) recordFallbackNextDue(repo *domain.Repository) {
	interval := s.effectiveInterval(repo)
	if interval <= 0 {
		return
	}
	now := s.nowFn().UTC()
	s.mu.Lock()
	s.dueCache[repo.ID] = dueEntry{
		lastSyncedRaw: "",
		dueAt:         now.Add(s.jitteredDuration(interval)),
	}
	s.mu.Unlock()
}

func (s *Scheduler) jitteredDuration(interval time.Duration) time.Duration {
	if s.jitterFraction <= 0 {
		return interval
	}
	// Uniform random offset in [-jitterFraction, +jitterFraction].
	delta := (rand.Float64()*2 - 1) * s.jitterFraction
	d := time.Duration(float64(interval) * (1 + delta))
	if d <= 0 {
		return time.Millisecond
	}
	return d
}
