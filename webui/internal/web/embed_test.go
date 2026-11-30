package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMultiPageRoutesAndIsolation(t *testing.T) {
	h := NewHandler()

	for _, cur := range pages {
		req := httptest.NewRequest(http.MethodGet, cur.Path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", cur.Path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s expected text/html, got %q", cur.Path, ct)
		}
		for _, hdr := range []string{"X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy", "Cache-Control"} {
			if rec.Header().Get(hdr) == "" {
				t.Fatalf("GET %s missing security header %s", cur.Path, hdr)
			}
		}

		body := rec.Body.String()
		wantTitle := "<title>" + cur.Title + " · SRVOR 多模态大模型综合实验台</title>"
		if !strings.Contains(body, wantTitle) {
			t.Fatalf("GET %s missing title %q", cur.Path, wantTitle)
		}
		wantDataPage := `<body data-page="` + cur.ID + `">`
		if !strings.Contains(body, wantDataPage) {
			t.Fatalf("GET %s missing %q", cur.Path, wantDataPage)
		}
		if !strings.Contains(body, `<script src="/core.js"></script>`) {
			t.Fatalf("GET %s missing /core.js", cur.Path)
		}

		for _, other := range pages {
			navLink := `href="` + other.Path + `"`
			if !strings.Contains(body, navLink) {
				t.Fatalf("GET %s missing nav link %q", cur.Path, navLink)
			}
			activeNav := `class="nav-item active" href="` + other.Path + `" data-tab="` + other.ID + `" aria-current="page"`
			tabSection := `id="tab-` + other.ID + `"`
			scriptTag := `<script src="` + other.Script + `"></script>`
			if other.ID == cur.ID {
				if !strings.Contains(body, activeNav) {
					t.Fatalf("GET %s missing active nav marker %q", cur.Path, activeNav)
				}
				if !strings.Contains(body, tabSection) {
					t.Fatalf("GET %s missing section %q", cur.Path, tabSection)
				}
				if !strings.Contains(body, scriptTag) {
					t.Fatalf("GET %s missing script %q", cur.Path, scriptTag)
				}
			} else {
				if strings.Contains(body, activeNav) {
					t.Fatalf("GET %s unexpectedly marked %q active", cur.Path, other.ID)
				}
				if strings.Contains(body, tabSection) {
					t.Fatalf("GET %s unexpectedly included other section %q", cur.Path, tabSection)
				}
				if strings.Contains(body, scriptTag) {
					t.Fatalf("GET %s unexpectedly included other script %q", cur.Path, scriptTag)
				}
			}
		}
	}
}

func TestRootRedirectsAssetsAndErrors(t *testing.T) {
	h := NewHandler()

	// GET / renders default chat page
	recRoot := httptest.NewRecorder()
	h.ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "/", nil))
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), `<body data-page="chat">`) {
		t.Fatalf("GET / expected 200 chat page, got %d", recRoot.Code)
	}

	// Redirect rules preserve query string
	redirects := []struct {
		from string
		to   string
	}{
		{"/index.html", "/chat"},
		{"/api", "/api-docs"},
		{"/api/", "/api-docs"},
		{"/video/", "/video"},
		{"/image/?auto_load_4k=1", "/image?auto_load_4k=1"},
	}
	for _, tc := range redirects {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.from, nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != tc.to {
			t.Fatalf("GET %s expected 302 -> %q, got %d %q", tc.from, tc.to, rec.Code, rec.Header().Get("Location"))
		}
	}

	// Static assets return 200 with expected MIME types
	for _, asset := range []struct {
		path     string
		wantType string
	}{
		{"/core.js", "javascript"},
		{"/styles.css", "text/css"},
		{"/video.js", "javascript"},
		{"/pdf-reader.js", "javascript"},
		{"/vendor/pdfjs/pdf.min.mjs", "javascript"},
		{"/vendor/pdfjs/pdf.worker.min.mjs", "javascript"},
		{"/vendor/pdfjs/cmaps/Adobe-GB1-UCS2.bcmap", "application/octet-stream"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, asset.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", asset.path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, asset.wantType) {
			t.Fatalf("GET %s expected Content-Type containing %q, got %q", asset.path, asset.wantType, ct)
		}
	}

	// Unknown path returns 404
	rec404 := httptest.NewRecorder()
	h.ServeHTTP(rec404, httptest.NewRequest(http.MethodGet, "/does-not-exist", nil))
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("GET /does-not-exist expected 404, got %d", rec404.Code)
	}

	// Non-GET/HEAD on page route returns 405
	rec405 := httptest.NewRecorder()
	h.ServeHTTP(rec405, httptest.NewRequest(http.MethodPost, "/video", nil))
	if rec405.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /video expected 405, got %d", rec405.Code)
	}
}
