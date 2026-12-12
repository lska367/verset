package api

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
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
// carrying an Idempotency-Key header.
type IdempotencyStore struct {
	mu      sync.Mutex
	maxKeys int
	ttl     time.Duration
	nowFn   func() time.Time
	entries map[string]*idempotencyEntry
	order   *list.List
	inflight map[string]struct{}
}

// NewIdempotencyStore builds a bounded 24-hour idempotency response cache.
func NewIdempotencyStore(maxKeys int, ttl time.Duration, nowFn func() time.Time) *IdempotencyStore {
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
	}
}

func (s *IdempotencyStore) lookup(key string) (*idempotencyEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ent, ok := s.entries[key]
	if !ok {
		return nil, false
	}
	if !s.nowFn().Before(ent.expiresAt) {
		s.order.Remove(ent.elem)
		delete(s.entries, key)
		return nil, false
	}
	s.order.MoveToFront(ent.elem)
	return ent, true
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

func (s *IdempotencyStore) put(key, bodyHash string, status int, contentType string, body []byte) {
	if status >= 500 || status == http.StatusTooManyRequests || len(body) > maxCachedResponseBytes {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if existing, ok := s.entries[key]; ok {
		existing.bodyHash = bodyHash
		existing.statusCode = status
		existing.contentType = contentType
		existing.body = append([]byte(nil), body...)
		existing.expiresAt = s.nowFn().Add(s.ttl)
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

	ent := &idempotencyEntry{
		key:         key,
		bodyHash:    bodyHash,
		statusCode:  status,
		contentType: contentType,
		body:        append([]byte(nil), body...),
		expiresAt:   s.nowFn().Add(s.ttl),
	}
	ent.elem = s.order.PushFront(ent)
	s.entries[key] = ent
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

		if ent, ok := s.idempotency.lookup(compositeKey); ok {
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

		rec := newBufferedResponseWriter()
		next.ServeHTTP(rec, r)

		for k, vals := range rec.header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(rec.statusCode)
		if !rec.exceeded {
			s.idempotency.put(compositeKey, bodyHash, rec.statusCode, rec.header.Get("Content-Type"), rec.buf.Bytes())
		}
		_, _ = w.Write(rec.buf.Bytes())
	})
}
