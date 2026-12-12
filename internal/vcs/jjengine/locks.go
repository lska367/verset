package jjengine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/verset-dev/verset/internal/domain"
)

type repoSlot struct {
	ch chan struct{}
}

type activePushLease struct {
	lease    *PushLease
	lock     *RepoLockHandle
	timer    *time.Timer
	disarmed bool
	released bool
	mu       sync.Mutex
}

// RepoLockManager coordinates per-repository two-level write serialization
// (in-process cancelable mutex + OS advisory flock) and push hook leases.
type RepoLockManager struct {
	reposDir string
	leaseTTL time.Duration

	mu     sync.Mutex
	slots  map[string]*repoSlot
	leases map[string]*activePushLease
}

// NewRepoLockManager initializes a lock manager rooted at reposDir.
func NewRepoLockManager(reposDir string, leaseTTL time.Duration) *RepoLockManager {
	if leaseTTL <= 0 {
		leaseTTL = 30 * time.Second
	}
	return &RepoLockManager{
		reposDir: reposDir,
		leaseTTL: leaseTTL,
		slots:    make(map[string]*repoSlot),
		leases:   make(map[string]*activePushLease),
	}
}

func (m *RepoLockManager) getSlot(repoID string) *repoSlot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.slots[repoID]; ok {
		return s
	}
	s := &repoSlot{ch: make(chan struct{}, 1)}
	m.slots[repoID] = s
	return s
}

// RepoLockHandle represents an exclusive write lock on a single repository.
type RepoLockHandle struct {
	repoID string
	slot   *repoSlot
	file   *os.File
	once   sync.Once
}

// Unlock releases both the OS advisory flock and the in-process mutex slot.
func (h *RepoLockHandle) Unlock() {
	if h == nil {
		return
	}
	h.once.Do(func() {
		if h.file != nil {
			_ = syscall.Flock(int(h.file.Fd()), syscall.LOCK_UN)
			_ = h.file.Close()
			h.file = nil
		}
		if h.slot != nil {
			<-h.slot.ch
		}
	})
}

// AcquireWriteLock acquires the in-process cancelable mutex and OS flock on .repo.lock.
func (m *RepoLockManager) AcquireWriteLock(ctx context.Context, repoID string) (*RepoLockHandle, error) {
	if err := validateRepoID(repoID); err != nil {
		return nil, err
	}
	slot := m.getSlot(repoID)
	select {
	case slot.ch <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%w: %v", ErrLockTimeout, ctx.Err())
	}

	releaseSlotOnErr := true
	defer func() {
		if releaseSlotOnErr {
			<-slot.ch
		}
	}()

	repoDir := filepath.Join(m.reposDir, repoID)
	if err := os.MkdirAll(repoDir, 0o750); err != nil {
		return nil, fmt.Errorf("jjengine: ensure repo dir %q: %w", repoDir, err)
	}
	lockPath := filepath.Join(repoDir, ".repo.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o640)
	if err != nil {
		return nil, fmt.Errorf("jjengine: open lock file %q: %w", lockPath, err)
	}

	if err := acquireFlockWithContext(ctx, f); err != nil {
		_ = f.Close()
		return nil, err
	}

	releaseSlotOnErr = false
	return &RepoLockHandle{
		repoID: repoID,
		slot:   slot,
		file:   f,
	}, nil
}

func acquireFlockWithContext(ctx context.Context, f *os.File) error {
	fd := int(f.Fd())
	backoff := 2 * time.Millisecond
	const maxBackoff = 50 * time.Millisecond

	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) && !errors.Is(err, syscall.EINTR) {
			return fmt.Errorf("jjengine: flock failed: %w", err)
		}
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%w: flock wait canceled: %v", ErrLockTimeout, ctx.Err())
		case <-timer.C:
		}
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

func (m *RepoLockManager) registerPushLease(lease *PushLease, lock *RepoLockHandle) {
	entry := &activePushLease{
		lease: lease,
		lock:  lock,
	}

	m.mu.Lock()
	entry.mu.Lock()
	m.leases[lease.PushTxID] = entry
	entry.timer = time.AfterFunc(m.leaseTTL, func() {
		m.expirePushLease(lease.PushTxID)
	})
	entry.mu.Unlock()
	m.mu.Unlock()
}

func (m *RepoLockManager) lookupPushLease(pushTxID string) (*activePushLease, bool) {
	m.mu.Lock()
	entry, ok := m.leases[pushTxID]
	if !ok {
		m.mu.Unlock()
		return nil, false
	}
	entry.mu.Lock()
	m.mu.Unlock()
	defer entry.mu.Unlock()
	if entry.released {
		return nil, false
	}
	return entry, true
}

// disarmPushLeaseWatchdog atomically stops the lease TTL watchdog timer once CommitPushLease
// enters the commit critical section. From this point on, CommitPushLease's deferred
// releasePushLease owns unlocking the repository write lock.
func (m *RepoLockManager) disarmPushLeaseWatchdog(pushTxID string) bool {
	m.mu.Lock()
	entry, ok := m.leases[pushTxID]
	if !ok {
		m.mu.Unlock()
		return false
	}
	entry.mu.Lock()
	m.mu.Unlock()
	defer entry.mu.Unlock()
	if entry.released {
		return false
	}
	entry.disarmed = true
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	return true
}

func (m *RepoLockManager) expirePushLease(pushTxID string) bool {
	m.mu.Lock()
	entry, ok := m.leases[pushTxID]
	if !ok {
		m.mu.Unlock()
		return false
	}
	entry.mu.Lock()
	if entry.released || entry.disarmed {
		entry.mu.Unlock()
		m.mu.Unlock()
		return false
	}
	entry.released = true
	delete(m.leases, pushTxID)
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	lock := entry.lock
	entry.mu.Unlock()
	m.mu.Unlock()

	if lock != nil {
		lock.Unlock()
	}
	return true
}

func (m *RepoLockManager) releasePushLease(pushTxID string) bool {
	m.mu.Lock()
	entry, ok := m.leases[pushTxID]
	if ok {
		delete(m.leases, pushTxID)
	}
	m.mu.Unlock()
	if !ok {
		return false
	}

	entry.mu.Lock()
	if entry.released {
		entry.mu.Unlock()
		return false
	}
	entry.released = true
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	lock := entry.lock
	entry.mu.Unlock()

	if lock != nil {
		lock.Unlock()
	}
	return true
}

func (m *RepoLockManager) activeLeaseCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.leases)
}

// txJournal records an in-flight VCS mutation on disk so ReconcileOnStartup can recover
// deterministically if the process terminates between git/jj disk updates and SQLite commit.
type txJournal struct {
	TxID       string            `json:"tx_id"`
	TxKind     string            `json:"tx_kind"` // "git_push" | "mcp_patch" | "stack_merge" | "mirror_sync"
	RepoID     string            `json:"repo_id"`
	StackID    string            `json:"stack_id,omitempty"`
	PreJJOpID  string            `json:"pre_jj_op_id"`
	PreGitRefs map[string]string `json:"pre_git_refs,omitempty"`
	StartedAt  string            `json:"started_at"`
}

func writeTxJournal(path string, j txJournal) error {
	if j.StartedAt == "" {
		j.StartedAt = domain.NowUTC()
	}
	data, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return fmt.Errorf("jjengine: marshal tx_journal: %w", err)
	}
	return atomicWriteFile(path, data, 0o640)
}

func readTxJournal(path string) (*txJournal, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var j txJournal
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("jjengine: parse tx_journal %q: %w", path, err)
	}
	return &j, nil
}

func removeTxJournal(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("jjengine: mkdir %q: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return fmt.Errorf("jjengine: create temp file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("jjengine: write temp file %q: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("jjengine: chmod temp file %q: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("jjengine: fsync temp file %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("jjengine: close temp file %q: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("jjengine: rename %q -> %q: %w", tmpName, path, err)
	}
	cleanup = false
	return nil
}
