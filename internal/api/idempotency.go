package api

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/lska367/verset/internal/domain"
)

const (
	defaultIdempotencyTTL     = 24 * time.Hour
	defaultIdempotencyMaxKeys = 4096
	maxCachedResponseBytes    = 1 << 20 // 1 MiB cap per cached response
)

type idempotencyEntry struct {
	key         string
	bodyHash    string
	statusCode  int
	contentType string
	body        []byte
	expiresAt   time.Time
	elem        *list.Element
}

// IdempotencyStore provides bounded LRU + 24h TTL deduplication for POST requests
// carrying an Idempotency-Key header, optionally backed by durable SQLite storage
// (domain.IdempotencyStore) so keys survive server restarts.
type IdempotencyStore struct {
	mu       sync.Mutex
	maxKeys  int
	ttl      time.Duration
	nowFn    func() time.Time
	entries  map[string]*idempotencyEntry
	order    *list.List
	inflight map[string]struct{}
	db       domain.IdempotencyStore
}

// NewIdempotencyStore builds a bounded 24-hour in-memory idempotency response cache.
func NewIdempotencyStore(maxKeys int, ttl time.Duration, nowFn func() time.Time) *IdempotencyStore {
	return NewPersistentIdempotencyStore(nil, maxKeys, ttl, nowFn)
}

// NewPersistentIdempotencyStore builds a bounded 24-hour idempotency cache with optional
// durable persistence via domain.IdempotencyStore.
func NewPersistentIdempotencyStore(db domain.IdempotencyStore, maxKeys int, ttl time.Duration, nowFn func() time.Time) *IdempotencyStore {
	if maxKeys <= 0 {
		maxKeys = defaultIdempotencyMaxKeys
	}
	if ttl <= 0 {
		ttl = defaultIdempotencyTTL
	}
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &IdempotencyStore{
		maxKeys:  maxKeys,
		ttl:      ttl,
		nowFn:    nowFn,
		entries:  make(map[string]*idempotencyEntry),
		order:    list.New(),
		inflight: make(map[string]struct{}),
		db:       db,
	}
}

// SetPersistentStore attaches or replaces the backing durable IdempotencyStore.
func (s *IdempotencyStore) SetPersistentStore(db domain.IdempotencyStore) {
	s.mu.Lock()
	s.db = db
	s.mu.Unlock()
}

func (s *IdempotencyStore) lookup(ctx context.Context, key string) (*idempotencyEntry, bool) {
	s.mu.Lock()
	if ent, ok := s.entries[key]; ok {
		if s.nowFn().Before(ent.expiresAt) {
			s.order.MoveToFront(ent.elem)
			cp := *ent
			cp.body = append([]byte(nil), ent.body...)
			s.mu.Unlock()
			return &cp, true
		}
		s.order.Remove(ent.elem)
		delete(s.entries, key)
	}
	db := s.db
	s.mu.Unlock()

	if db == nil {
		return nil, false
	}

	rec, err := db.GetIdempotencyRecord(ctx, key)
	if err != nil || rec == nil {
		return nil, false
	}
	expiresAt, parseErr := domain.ParseUTC(rec.ExpiresAt)
	if parseErr != nil || !s.nowFn().Before(expiresAt) {
		return nil, false
	}

	ent := &idempotencyEntry{
		key:         rec.CacheKey,
		bodyHash:    rec.RequestHash,
		statusCode:  rec.StatusCode,
		contentType: rec.ContentType,
		body:        append([]byte(nil), rec.ResponseBody...),
		expiresAt:   expiresAt,
	}
	s.putMemoryLockedEntry(ent)
	return ent, true
}

func (s *IdempotencyStore) putMemoryLockedEntry(ent *idempotencyEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.entries[ent.key]; ok {
		existing.bodyHash = ent.bodyHash
		existing.statusCode = ent.statusCode
		existing.contentType = ent.contentType
		existing.body = append([]byte(nil), ent.body...)
		existing.expiresAt = ent.expiresAt
		s.order.MoveToFront(existing.elem)
		return
	}

	for s.order.Len() >= s.maxKeys {
		back := s.order.Back()
		if back == nil {
			break
		}
		evict := back.Value.(*idempotencyEntry)
		s.order.Remove(back)
		delete(s.entries, evict.key)
	}

	copyEnt := &idempotencyEntry{
		key:         ent.key,
		bodyHash:    ent.bodyHash,
		statusCode:  ent.statusCode,
		contentType: ent.contentType,
		body:        append([]byte(nil), ent.body...),
		expiresAt:   ent.expiresAt,
	}
	copyEnt.elem = s.order.PushFront(copyEnt)
	s.entries[copyEnt.key] = copyEnt
}

func (s *IdempotencyStore) acquireInflight(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, busy := s.inflight[key]; busy {
		return false
	}
	s.inflight[key] = struct{}{}
	return true
}

func (s *IdempotencyStore) releaseInflight(key string) {
	s.mu.Lock()
	delete(s.inflight, key)
	s.mu.Unlock()
}

func (s *IdempotencyStore) put(ctx context.Context, key, method, path, bodyHash string, status int, contentType string, body []byte) {
	if status >= 500 || status == http.StatusTooManyRequests || len(body) > maxCachedResponseBytes {
		return
	}
	now := s.nowFn()
	expiresAt := now.Add(s.ttl)

	ent := &idempotencyEntry{
		key:         key,
		bodyHash:    bodyHash,
		statusCode:  status,
		contentType: contentType,
		body:        append([]byte(nil), body...),
		expiresAt:   expiresAt,
	}
	s.putMemoryLockedEntry(ent)

	s.mu.Lock()
	db := s.db
	s.mu.Unlock()

	if db != nil {
		_ = db.UpsertIdempotencyRecord(ctx, &domain.IdempotencyRecord{
			CacheKey:     key,
			Method:       method,
			Path:         path,
			RequestHash:  bodyHash,
			StatusCode:   status,
			ContentType:  contentType,
			ResponseBody: append([]byte(nil), body...),
			ExpiresAt:    domain.FormatUTC(expiresAt),
			CreatedAt:    domain.FormatUTC(now),
		})
	}
}

type bufferedResponseWriter struct {
	header      http.Header
	statusCode  int
	wroteHeader bool
	buf         bytes.Buffer
	exceeded    bool
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{
		header:     make(http.Header),
		statusCode: http.StatusOK,
	}
}

func (w *bufferedResponseWriter) Header() http.Header { return w.header }

func (w *bufferedResponseWriter) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.statusCode = code
	w.wroteHeader = true
}

func (w *bufferedResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if !w.exceeded && w.buf.Len()+len(p) <= maxCachedResponseBytes {
		w.buf.Write(p)
	} else {
		w.exceeded = true
	}
	return len(p), nil
}

func (s *Router) idempotencyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || s.idempotency == nil {
			next.ServeHTTP(w, r)
			return
		}
		idemKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if idemKey == "" {
			next.ServeHTTP(w, r)
			return
		}
		if len(idemKey) > 256 {
			writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "Idempotency-Key exceeds 256 characters")
			return
		}

		// Read and hash the request body cleanly so downstream handlers still read r.Body.
		var bodyHash string
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxTelemetryBodyBytes)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				writeProblem(w, r, http.StatusBadRequest, "BAD_REQUEST", "failed to read request body")
				return
			}
			sum := sha256.Sum256(raw)
			bodyHash = hex.EncodeToString(sum[:])
			r.Body = io.NopCloser(bytes.NewReader(raw))
		} else {
			sum := sha256.Sum256(nil)
			bodyHash = hex.EncodeToString(sum[:])
		}

		actorPart := "anon:" + clientIP(r)
		if act, ok := actorFromContext(r.Context()); ok {
			if act.Claims != nil && act.Claims.TokenID != "" {
				actorPart = "tok:" + act.Claims.TokenID
			} else if act.User != nil {
				actorPart = "usr:" + act.User.ID
			}
		}
		compositeKey := actorPart + "|" + r.Method + "|" + r.URL.Path + "|" + idemKey

		if ent, ok := s.idempotency.lookup(r.Context(), compositeKey); ok {
			if ent.bodyHash != bodyHash {
				writeProblem(w, r, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Idempotency-Key already used with a different request payload")
				return
			}
			if ent.contentType != "" {
				w.Header().Set("Content-Type", ent.contentType)
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Idempotency-Replayed", "true")
			w.WriteHeader(ent.statusCode)
			_, _ = w.Write(ent.body)
			return
		}

		if !s.idempotency.acquireInflight(compositeKey) {
			writeProblem(w, r, http.StatusConflict, "IDEMPOTENCY_IN_FLIGHT", "concurrent request with identical Idempotency-Key is still in progress")
			return
		}
		defer s.idempotency.releaseInflight(compositeKey)

		// Re-check persistent/memory cache after acquiring in-flight guard.
		if ent, ok := s.idempotency.lookup(r.Context(), compositeKey); ok {
			if ent.bodyHash != bodyHash {
				writeProblem(w, r, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "Idempotency-Key already used with a different request payload")
				return
			}
			if ent.contentType != "" {
				w.Header().Set("Content-Type", ent.contentType)
			}
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("X-Idempotency-Replayed", "true")
			w.WriteHeader(ent.statusCode)
			_, _ = w.Write(ent.body)
			return
		}

		rec := newBufferedResponseWriter()
		next.ServeHTTP(rec, r)

		for k, vals := range rec.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.statusCode)
		if !rec.exceeded {
			s.idempotency.put(r.Context(), compositeKey, r.Method, r.URL.Path, bodyHash, rec.statusCode, rec.header.Get("Content-Type"), rec.buf.Bytes())
		}
		_, _ = w.Write(rec.buf.Bytes())
	})
}
