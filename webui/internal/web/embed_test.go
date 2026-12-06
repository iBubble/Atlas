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
		{"/music/", "/music"},
		{"/voiceclone/", "/voiceclone"},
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
		{"/recast.js", "javascript"},
		{"/music.js", "javascript"},
		{"/pdf-reader.js", "javascript"},
		{"/doc-utils.js", "javascript"},
		{"/office-word.js", "javascript"},
		{"/office-sheet.js", "javascript"},
		{"/office-ppt.js", "javascript"},
		{"/text-zip-reader.js", "javascript"},
		{"/media-reader.js", "javascript"},
		{"/chat-attachments.js", "javascript"},
		{"/gallery.js", "javascript"},
		{"/components.css", "text/css"},
		{"/vendor/pdfjs/pdf.min.mjs", "javascript"},
		{"/vendor/pdfjs/pdf.worker.min.mjs", "javascript"},
		{"/vendor/pdfjs/cmaps/Adobe-GB1-UCS2.bcmap", "application/octet-stream"},
		{"/vendor/jszip/jszip.min.js", "javascript"},
		{"/vendor/xlsx/xlsx.full.min.js", "javascript"},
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

func TestGalleryHoverPlaybackAssets(t *testing.T) {
	h := NewHandler()

	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/gallery.js", nil))
	if recJS.Code != http.StatusOK {
		t.Fatalf("GET /gallery.js expected 200, got %d", recJS.Code)
	}
	jsBody := recJS.Body.String()
	for _, want := range []string{"bindVideoHoverPlayback", "mouseenter", "mouseleave", "NotAllowedError"} {
		if !strings.Contains(jsBody, want) {
			t.Fatalf("GET /gallery.js missing %q", want)
		}
	}

	recCSS := httptest.NewRecorder()
	h.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, "/components.css", nil))
	if recCSS.Code != http.StatusOK {
		t.Fatalf("GET /components.css expected 200, got %d", recCSS.Code)
	}
	if !strings.Contains(recCSS.Body.String(), ".gallery-mute-hint") {
		t.Fatalf("GET /components.css missing .gallery-mute-hint")
	}

	recChat := httptest.NewRecorder()
	h.ServeHTTP(recChat, httptest.NewRequest(http.MethodGet, "/chat.js", nil))
	if recChat.Code != http.StatusOK {
		t.Fatalf("GET /chat.js expected 200, got %d", recChat.Code)
	}
	chatBody := recChat.Body.String()
	for _, want := range []string{"上传文件", "上限 200MB", "chat-attachments.js", "media-reader.js"} {
		if !strings.Contains(chatBody, want) {
			t.Fatalf("GET /chat.js missing %q", want)
		}
	}
}

func TestImageStaticFlattenAsset(t *testing.T) {
	h := NewHandler()
	recJS := httptest.NewRecorder()
	h.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/image.js", nil))
	if recJS.Code != http.StatusOK {
		t.Fatalf("GET /image.js expected 200, got %d", recJS.Code)
	}
	jsBody := recJS.Body.String()
	for _, want := range []string{"flattenToStaticImageFile", "needsStaticFlatten", "isJpegMultiFrame"} {
		if !strings.Contains(jsBody, want) {
			t.Fatalf("GET /image.js missing %q", want)
		}
	}
}

func TestTopbarTelemetryAssets(t *testing.T) {
	h := NewHandler()
	for _, cur := range pages {
		recPage := httptest.NewRecorder()
		h.ServeHTTP(recPage, httptest.NewRequest(http.MethodGet, cur.Path, nil))
		if recPage.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d", cur.Path, recPage.Code)
		}
		body := recPage.Body.String()
		for _, want := range []string{`id="telemetry-strip"`, `id="telemetry-badges"`, `id="telemetry-popover"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET %s missing %q", cur.Path, want)
			}
		}
	}

	recCore := httptest.NewRecorder()
	h.ServeHTTP(recCore, httptest.NewRequest(http.MethodGet, "/core.js", nil))
	if recCore.Code != http.StatusOK {
		t.Fatalf("GET /core.js expected 200, got %d", recCore.Code)
	}
	coreBody := recCore.Body.String()
	for _, want := range []string{"refreshTelemetry", "/api/telemetry", "renderTelemetryPopover", `data-tele-focus="queue"`, "renderActiveTasksList", "initStatusBarHover"} {
		if !strings.Contains(coreBody, want) {
			t.Fatalf("GET /core.js missing %q", want)
		}
	}
	statusStart := strings.Index(coreBody, "function renderStatusBar()")
	statusEnd := strings.Index(coreBody, "async function refreshStatus()")
	if statusStart < 0 || statusEnd <= statusStart {
		t.Fatalf("failed to locate renderStatusBar block in /core.js")
	}
	statusFn := coreBody[statusStart:statusEnd]
	if strings.Contains(statusFn, "latency_ms") || strings.Contains(statusFn, `online: "在线"`) {
		t.Fatalf("renderStatusBar should hide online text and latency_ms, got:\n%s", statusFn)
	}

	recCSS := httptest.NewRecorder()
	h.ServeHTTP(recCSS, httptest.NewRequest(http.MethodGet, "/styles.css", nil))
	if recCSS.Code != http.StatusOK {
		t.Fatalf("GET /styles.css expected 200, got %d", recCSS.Code)
	}
	cssBody := recCSS.Body.String()
	for _, want := range []string{".telemetry-strip", ".telemetry-popover", ".tele-chip", ".tele-task-item", ".status-popover", ".status-q-badge", "flex-wrap: nowrap", ".status-bar::-webkit-scrollbar"} {
		if !strings.Contains(cssBody, want) {
			t.Fatalf("GET /styles.css missing %q", want)
		}
	}
}
