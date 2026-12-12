package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestHandlerEmbeddedBuildSmokeAndReservedRoutes(t *testing.T) {
	h := Handler()

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("GET / Content-Type = %q, want text/html", ct)
	}
	if !strings.Contains(rec.Body.String(), "Verset") {
		t.Fatalf("GET / body missing Verset branding: %q", rec.Body.String())
	}

	reserved := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api"},
		{http.MethodGet, "/api/v1/healthz"},
		{http.MethodPost, "/api/v1/repositories"},
		{http.MethodGet, "/mcp"},
		{http.MethodPost, "/mcp"},
		{http.MethodDelete, "/mcp"},
		{http.MethodGet, "/mcp/stream"},
		{http.MethodGet, "/alice/core.git"},
		{http.MethodGet, "/alice/core.git/info/refs?service=git-upload-pack"},
		{http.MethodPost, "/alice/core.git/git-receive-pack"},
		{http.MethodPost, "/alice/core.git/git-upload-pack"},
	}

	for _, tc := range reserved {
		r := httptest.NewRequest(tc.method, tc.path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s %s status = %d, want 404 (must not be swallowed by SPA)", tc.method, tc.path, w.Code)
		}
	}

	postRoot := httptest.NewRequest(http.MethodPost, "/", nil)
	postRec := httptest.NewRecorder()
	h.ServeHTTP(postRec, postRoot)
	if postRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST / status = %d, want 405", postRec.Code)
	}
}

func TestNewHandlerPlaceholderMode(t *testing.T) {
	placeholderFS := fstest.MapFS{
		"placeholder.txt": &fstest.MapFile{Data: []byte("placeholder build file\n")},
	}
	h := NewHandler(placeholderFS)

	for _, p := range []string{"/", "/repos/acme/core/intents"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", p, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", p, ct)
		}
		if !strings.Contains(rec.Body.String(), "npm run build") {
			t.Fatalf("GET %s expected build guidance HTML, got %q", p, rec.Body.String())
		}
	}

	reqTxt := httptest.NewRequest(http.MethodGet, "/placeholder.txt", nil)
	recTxt := httptest.NewRecorder()
	h.ServeHTTP(recTxt, reqTxt)
	if recTxt.Code != http.StatusOK || !strings.Contains(recTxt.Body.String(), "placeholder build file") {
		t.Fatalf("GET /placeholder.txt got (%d, %q)", recTxt.Code, recTxt.Body.String())
	}

	reqAPI := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	recAPI := httptest.NewRecorder()
	h.ServeHTTP(recAPI, reqAPI)
	if recAPI.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/healthz status = %d, want 404", recAPI.Code)
	}
}

func TestNewHandlerSPAStaticAssetsAndFallback(t *testing.T) {
	spaFS := fstest.MapFS{
		"index.html":                  &fstest.MapFile{Data: []byte("<!doctype html><html><body>Verset App</body></html>")},
		"_app/immutable/entry.js":     &fstest.MapFile{Data: []byte("console.log('verset');")},
		"_app/immutable/app.css":      &fstest.MapFile{Data: []byte("body{margin:0}")},
		"favicon.svg":                 &fstest.MapFile{Data: []byte("<svg></svg>")},
		"placeholder.txt":             &fstest.MapFile{Data: []byte("placeholder")},
	}
	h := NewHandler(spaFS)

	t.Run("root and index.html serve SPA shell without redirect", func(t *testing.T) {
		for _, p := range []string{"/", "/index.html"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", p, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "Verset App") {
				t.Fatalf("GET %s missing SPA body: %q", p, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
				t.Fatalf("GET %s Cache-Control = %q, want no-cache", p, cc)
			}
		}
	})

	t.Run("immutable static assets served with proper MIME and cache headers", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/_app/immutable/entry.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET entry.js status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Fatalf("GET entry.js Content-Type = %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Fatalf("GET entry.js Cache-Control = %q, want immutable", cc)
		}
		if !strings.Contains(rec.Body.String(), "console.log") {
			t.Fatalf("GET entry.js body = %q", rec.Body.String())
		}
	})

	t.Run("missing _app chunk returns 404 instead of HTML", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/_app/immutable/missing.js", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET missing chunk status = %d, want 404", rec.Code)
		}
	})

	t.Run("client deep links including repo dots fall back to index.html", func(t *testing.T) {
		for _, p := range []string{"/repos/acme/core/intents/01945c10", "/repos/acme/v1.0.service/stacks/01945c18"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", p, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "Verset App") {
				t.Fatalf("GET %s did not fall back to SPA index.html", p)
			}
		}
	})

	t.Run("reserved paths never swallowed even with SPA present", func(t *testing.T) {
		for _, p := range []string{"/api/v1/healthz", "/mcp", "/acme/core.git/info/refs", "/acme/core.git"} {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s status = %d, want 404", p, rec.Code)
			}
		}
	})

	t.Run("HEAD request returns headers with empty body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodHead, "/", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("HEAD / status = %d, want 200", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Fatalf("HEAD / body length = %d, want 0", rec.Body.Len())
		}
	})
}
