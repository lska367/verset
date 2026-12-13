package api

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lska367/verset/internal/domain"
)

type httpMetricKey struct {
	method string
	route  string
	status string
}

type httpLatencyKey struct {
	method string
	route  string
}

type latencyBucket struct {
	count   atomic.Int64
	sumNano atomic.Int64
}

// MetricsRegistry provides a zero-dependency pure-Go Prometheus v0.0.4 metrics collector
// using sync/atomic counters and gauges for HTTP traffic, SSE streams, Go runtime, and store stats.
type MetricsRegistry struct {
	mu           sync.RWMutex
	httpRequests map[httpMetricKey]*atomic.Int64
	httpLatency  map[httpLatencyKey]*latencyBucket
	sseActive    atomic.Int64
	sseTotal     atomic.Int64
}

// NewMetricsRegistry creates a new MetricsRegistry instance.
func NewMetricsRegistry() *MetricsRegistry {
	return &MetricsRegistry{
		httpRequests: make(map[httpMetricKey]*atomic.Int64),
		httpLatency:  make(map[httpLatencyKey]*latencyBucket),
	}
}

// RecordHTTP records one completed HTTP request's status code and latency.
func (m *MetricsRegistry) RecordHTTP(method, route string, status int, d time.Duration) {
	if m == nil {
		return
	}
	if route == "" {
		route = "unmatched"
	}
	reqKey := httpMetricKey{
		method: strings.ToUpper(method),
		route:  route,
		status: strconv.Itoa(status),
	}
	latKey := httpLatencyKey{
		method: reqKey.method,
		route:  route,
	}

	m.mu.RLock()
	cnt := m.httpRequests[reqKey]
	lat := m.httpLatency[latKey]
	m.mu.RUnlock()

	if cnt == nil || lat == nil {
		m.mu.Lock()
		if cnt = m.httpRequests[reqKey]; cnt == nil {
			cnt = &atomic.Int64{}
			m.httpRequests[reqKey] = cnt
		}
		if lat = m.httpLatency[latKey]; lat == nil {
			lat = &latencyBucket{}
			m.httpLatency[latKey] = lat
		}
		m.mu.Unlock()
	}

	cnt.Add(1)
	lat.count.Add(1)
	if d > 0 {
		lat.sumNano.Add(d.Nanoseconds())
	}
}

// IncSSEActive increments active and cumulative SSE connection counters.
func (m *MetricsRegistry) IncSSEActive() {
	if m == nil {
		return
	}
	m.sseActive.Add(1)
	m.sseTotal.Add(1)
}

// DecSSEActive decrements the active SSE connection gauge.
func (m *MetricsRegistry) DecSSEActive() {
	if m == nil {
		return
	}
	m.sseActive.Add(-1)
}

// ActiveSSEConnections returns the current number of active SSE subscribers.
func (m *MetricsRegistry) ActiveSSEConnections() int64 {
	if m == nil {
		return 0
	}
	return m.sseActive.Load()
}

type statusCapturingWriter struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
}

func (w *statusCapturingWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.statusCode = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusCapturingWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.statusCode = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusCapturingWriter) Flush() {
	if fl, ok := w.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

func (w *statusCapturingWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Router) metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.metrics == nil {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusCapturingWriter{
			ResponseWriter: w,
			statusCode:     http.StatusOK,
		}
		next.ServeHTTP(sw, r)

		routePattern := ""
		if rctx := chi.RouteContext(r.Context()); rctx != nil {
			routePattern = rctx.RoutePattern()
		}
		if routePattern == "" {
			routePattern = r.URL.Path
		}
		s.metrics.RecordHTTP(r.Method, routePattern, sw.statusCode, time.Since(start))
	})
}

func (s *Router) handleMetrics(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder

	// 1. HTTP Request Totals
	b.WriteString("# HELP verset_http_requests_total Total number of HTTP requests handled by Verset.\n")
	b.WriteString("# TYPE verset_http_requests_total counter\n")
	if s.metrics != nil {
		s.metrics.mu.RLock()
		reqKeys := make([]httpMetricKey, 0, len(s.metrics.httpRequests))
		for k := range s.metrics.httpRequests {
			reqKeys = append(reqKeys, k)
		}
		sort.Slice(reqKeys, func(i, j int) bool {
			if reqKeys[i].route != reqKeys[j].route {
				return reqKeys[i].route < reqKeys[j].route
			}
			if reqKeys[i].method != reqKeys[j].method {
				return reqKeys[i].method < reqKeys[j].method
			}
			return reqKeys[i].status < reqKeys[j].status
		})
		for _, k := range reqKeys {
			val := s.metrics.httpRequests[k].Load()
			fmt.Fprintf(&b, "verset_http_requests_total{method=%q,route=%q,status=%q} %d\n",
				escapePromLabel(k.method), escapePromLabel(k.route), escapePromLabel(k.status), val)
		}

		// 2. HTTP Latency Summary (sum / count in seconds)
		b.WriteString("# HELP verset_http_request_duration_seconds HTTP request duration in seconds.\n")
		b.WriteString("# TYPE verset_http_request_duration_seconds summary\n")
		latKeys := make([]httpLatencyKey, 0, len(s.metrics.httpLatency))
		for k := range s.metrics.httpLatency {
			latKeys = append(latKeys, k)
		}
		sort.Slice(latKeys, func(i, j int) bool {
			if latKeys[i].route != latKeys[j].route {
				return latKeys[i].route < latKeys[j].route
			}
			return latKeys[i].method < latKeys[j].method
		})
		for _, k := range latKeys {
			bucket := s.metrics.httpLatency[k]
			sumSec := float64(bucket.sumNano.Load()) / 1e9
			cnt := bucket.count.Load()
			fmt.Fprintf(&b, "verset_http_request_duration_seconds_sum{method=%q,route=%q} %.9f\n",
				escapePromLabel(k.method), escapePromLabel(k.route), sumSec)
			fmt.Fprintf(&b, "verset_http_request_duration_seconds_count{method=%q,route=%q} %d\n",
				escapePromLabel(k.method), escapePromLabel(k.route), cnt)
		}
		s.metrics.mu.RUnlock()

		// 3. SSE Active Connections
		b.WriteString("# HELP verset_sse_active_connections Current number of active SSE event stream connections.\n")
		b.WriteString("# TYPE verset_sse_active_connections gauge\n")
		fmt.Fprintf(&b, "verset_sse_active_connections %d\n", s.metrics.sseActive.Load())
		b.WriteString("# HELP verset_sse_connections_total Cumulative SSE event stream connections.\n")
		b.WriteString("# TYPE verset_sse_connections_total counter\n")
		fmt.Fprintf(&b, "verset_sse_connections_total %d\n", s.metrics.sseTotal.Load())
	}

	// 4. Go Runtime Gauges
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	b.WriteString("# HELP go_goroutines Number of goroutines that currently exist.\n")
	b.WriteString("# TYPE go_goroutines gauge\n")
	fmt.Fprintf(&b, "go_goroutines %d\n", runtime.NumGoroutine())

	b.WriteString("# HELP go_memstats_alloc_bytes Number of bytes allocated and still in use.\n")
	b.WriteString("# TYPE go_memstats_alloc_bytes gauge\n")
	fmt.Fprintf(&b, "go_memstats_alloc_bytes %d\n", ms.Alloc)

	b.WriteString("# HELP go_memstats_heap_alloc_bytes Number of heap bytes allocated and still in use.\n")
	b.WriteString("# TYPE go_memstats_heap_alloc_bytes gauge\n")
	fmt.Fprintf(&b, "go_memstats_heap_alloc_bytes %d\n", ms.HeapAlloc)

	b.WriteString("# HELP go_memstats_heap_inuse_bytes Number of heap bytes that are in use.\n")
	b.WriteString("# TYPE go_memstats_heap_inuse_bytes gauge\n")
	fmt.Fprintf(&b, "go_memstats_heap_inuse_bytes %d\n", ms.HeapInuse)

	b.WriteString("# HELP go_memstats_sys_bytes Number of bytes obtained from system.\n")
	b.WriteString("# TYPE go_memstats_sys_bytes gauge\n")
	fmt.Fprintf(&b, "go_memstats_sys_bytes %d\n", ms.Sys)

	b.WriteString("# HELP go_memstats_mallocs_total Total number of mallocs.\n")
	b.WriteString("# TYPE go_memstats_mallocs_total counter\n")
	fmt.Fprintf(&b, "go_memstats_mallocs_total %d\n", ms.Mallocs)

	b.WriteString("# HELP go_gc_cycles_total Total number of completed GC cycles.\n")
	b.WriteString("# TYPE go_gc_cycles_total counter\n")
	fmt.Fprintf(&b, "go_gc_cycles_total %d\n", ms.NumGC)

	// 5. Domain Store Gauges (best-effort bounded scan)
	repoCount, stackCount, openStackCount, verifyCount, auditCount := s.collectStoreMetricCounts(r.Context())
	b.WriteString("# HELP verset_repositories_total Total number of repositories in the control plane.\n")
	b.WriteString("# TYPE verset_repositories_total gauge\n")
	fmt.Fprintf(&b, "verset_repositories_total %d\n", repoCount)

	b.WriteString("# HELP verset_stacks_total Total number of change stacks across repositories.\n")
	b.WriteString("# TYPE verset_stacks_total gauge\n")
	fmt.Fprintf(&b, "verset_stacks_total %d\n", stackCount)

	b.WriteString("# HELP verset_stacks_open_total Number of currently open change stacks.\n")
	b.WriteString("# TYPE verset_stacks_open_total gauge\n")
	fmt.Fprintf(&b, "verset_stacks_open_total %d\n", openStackCount)

	b.WriteString("# HELP verset_verifications_total Total number of verification bundles.\n")
	b.WriteString("# TYPE verset_verifications_total gauge\n")
	fmt.Fprintf(&b, "verset_verifications_total %d\n", verifyCount)

	b.WriteString("# HELP verset_audit_events_total Total number of audit ledger events.\n")
	b.WriteString("# TYPE verset_audit_events_total gauge\n")
	fmt.Fprintf(&b, "verset_audit_events_total %d\n", auditCount)

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

func (s *Router) collectStoreMetricCounts(ctx context.Context) (repos, stacks, openStacks, verifications, audits int) {
	if s.store == nil {
		return 0, 0, 0, 0, 0
	}
	const maxPages = 10
	cursor := ""
	var allRepos []domain.Repository
	for page := 0; page < maxPages; page++ {
		batch, next, err := s.store.ListRepositories(ctx, cursor, maxPageLimit)
		if err != nil {
			break
		}
		allRepos = append(allRepos, batch...)
		if next == "" {
			break
		}
		cursor = next
	}
	repos = len(allRepos)

	for _, rp := range allRepos {
		stCursor := ""
		for page := 0; page < maxPages; page++ {
			batch, next, err := s.store.ListStacksByRepo(ctx, rp.ID, nil, stCursor, maxPageLimit)
			if err != nil {
				break
			}
			for _, st := range batch {
				stacks++
				if st.Status == domain.StackOpen {
					openStacks++
				}
				if changes, cErr := s.store.ListChangesByStack(ctx, st.ID); cErr == nil {
					for _, ch := range changes {
						if bundles, bErr := s.store.ListVerificationBundlesByChange(ctx, ch.ID); bErr == nil {
							verifications += len(bundles)
						}
					}
				}
			}
			if next == "" {
				break
			}
			stCursor = next
		}
	}

	if s.globalAudit != nil {
		aCursor := ""
		for page := 0; page < maxPages; page++ {
			batch, next, err := s.globalAudit.ListGlobalAuditEvents(ctx, domain.AuditEventFilter{
				Cursor: aCursor,
				Limit:  maxPageLimit,
			})
			if err != nil {
				break
			}
			audits += len(batch)
			if next == "" {
				break
			}
			aCursor = next
		}
	} else {
		for _, rp := range allRepos {
			if batch, _, err := s.store.ListAuditEventsByRepo(ctx, rp.ID, "", maxPageLimit); err == nil {
				audits += len(batch)
			}
		}
	}
	return repos, stacks, openStacks, verifications, audits
}

func escapePromLabel(v string) string {
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, "\n", `\n`)
	return v
}
