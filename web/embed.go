package web

import (
	"bytes"
	"embed"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

//go:embed all:build
var embeddedBuildFS embed.FS

const placeholderHTML = `<!doctype html>
<html lang="en">
  <head>
    <meta charset="utf-8" />
    <meta name="viewport" content="width=device-width, initial-scale=1" />
    <title>Verset — Static UI Not Built</title>
    <style>
      body { font-family: ui-sans-serif, system-ui, -apple-system, sans-serif; background: #0f172a; color: #e2e8f0; margin: 0; padding: 3rem 1.5rem; line-height: 1.6; }
      main { max-width: 42rem; margin: 0 auto; background: #1e293b; border: 1px solid #334155; border-radius: 0.75rem; padding: 2rem; }
      h1 { margin-top: 0; font-size: 1.5rem; color: #f8fafc; }
      code, pre { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; background: #0f172a; border: 1px solid #334155; border-radius: 0.375rem; }
      code { padding: 0.125rem 0.375rem; color: #38bdf8; }
      pre { padding: 1rem; overflow-x: auto; color: #cbd5e1; }
      .meta { color: #94a3b8; font-size: 0.875rem; }
    </style>
  </head>
  <body>
    <main>
      <h1>Verset Web Console (Placeholder Build)</h1>
      <p>The control plane is running, and API / MCP / Git Smart HTTP endpoints remain active, but the static SvelteKit frontend assets in <code>web/build/</code> have not been compiled yet.</p>
      <pre>cd web &amp;&amp; npm install &amp;&amp; npm run build</pre>
      <p class="meta">Rebuild the Go binary after generating <code>web/build/index.html</code> to serve the embedded Verset HITL workbench.</p>
    </main>
  </body>
</html>
`

// FS returns the embedded static frontend filesystem rooted at web/build.
func FS() (fs.FS, error) {
	return fs.Sub(embeddedBuildFS, "build")
}

// Handler returns an http.Handler that serves the embedded SvelteKit static SPA
// with index.html history fallback while leaving /api/*, /mcp, and *.git/* uncaptured.
func Handler() http.Handler {
	sub, err := FS()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isReservedBackendPath(cleanURLPath(r.URL.Path)) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "embedded web filesystem unavailable", http.StatusInternalServerError)
		})
	}
	return NewHandler(sub)
}

// NewHandler wraps an arbitrary build fs.FS (useful for tests) with SPA static serving,
// index.html fallback, placeholder guidance, and backend route reservation guards.
func NewHandler(buildFS fs.FS) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if buildFS == nil {
			http.Error(w, "web filesystem is nil", http.StatusInternalServerError)
			return
		}

		cleanPath := cleanURLPath(r.URL.Path)
		if isReservedBackendPath(cleanPath) {
			http.NotFound(w, r)
			return
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		w.Header().Set("X-Content-Type-Options", "nosniff")

		if !hasFile(buildFS, "index.html") {
			rel := strings.TrimPrefix(cleanPath, "/")
			if rel == "placeholder.txt" && hasFile(buildFS, "placeholder.txt") {
				serveEmbeddedFile(w, r, buildFS, "placeholder.txt", "no-store")
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			if r.Method != http.MethodHead {
				_, _ = io.WriteString(w, placeholderHTML)
			}
			return
		}

		rel := strings.TrimPrefix(cleanPath, "/")
		if rel == "" || rel == "index.html" {
			serveEmbeddedFile(w, r, buildFS, "index.html", "no-cache")
			return
		}

		if info, err := fs.Stat(buildFS, rel); err == nil {
			if !info.IsDir() {
				cacheControl := "public, max-age=300"
				if strings.HasPrefix(rel, "_app/immutable/") {
					cacheControl = "public, max-age=31536000, immutable"
				}
				serveEmbeddedFile(w, r, buildFS, rel, cacheControl)
				return
			}
			dirIndex := path.Join(rel, "index.html")
			if hasFile(buildFS, dirIndex) {
				serveEmbeddedFile(w, r, buildFS, dirIndex, "no-cache")
				return
			}
		}

		// Never serve HTML fallback for missing compiled static bundle chunks.
		if strings.HasPrefix(rel, "_app/") {
			http.NotFound(w, r)
			return
		}

		serveEmbeddedFile(w, r, buildFS, "index.html", "no-cache")
	})
}

func cleanURLPath(rawPath string) string {
	if rawPath == "" {
		return "/"
	}
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	return path.Clean(rawPath)
}

func isReservedBackendPath(cleanPath string) bool {
	if cleanPath == "/api" || strings.HasPrefix(cleanPath, "/api/") {
		return true
	}
	if cleanPath == "/mcp" || strings.HasPrefix(cleanPath, "/mcp/") {
		return true
	}
	trimmed := strings.TrimPrefix(cleanPath, "/")
	if trimmed == "" {
		return false
	}
	for seg := range strings.SplitSeq(trimmed, "/") {
		if strings.HasSuffix(seg, ".git") {
			return true
		}
	}
	return false
}

func hasFile(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}

func serveEmbeddedFile(w http.ResponseWriter, r *http.Request, fsys fs.FS, name string, cacheControl string) {
	f, err := fsys.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}

	data, err := io.ReadAll(f)
	if err != nil {
		http.Error(w, "failed to read static asset", http.StatusInternalServerError)
		return
	}

	if ctype := mimeTypeForPath(name); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	if cacheControl != "" {
		w.Header().Set("Cache-Control", cacheControl)
	}

	http.ServeContent(w, r, path.Base(name), info.ModTime(), bytes.NewReader(data))
}

func mimeTypeForPath(name string) string {
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".html":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "application/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".svg":
		return "image/svg+xml"
	case ".json":
		return "application/json; charset=utf-8"
	case ".txt":
		return "text/plain; charset=utf-8"
	default:
		return mime.TypeByExtension(ext)
	}
}
