package share

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupShareTestDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	for _, sub := range []string{
		"videos", "public", "public/redland/music", "public/redland/keyframes",
		"public/looking_at_you/music", "public/looking_at_you/keyframes",
	} {
		if err := os.MkdirAll(filepath.Join(tmp, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string][]byte{
		filepath.Join(tmp, "videos", redlandVideoFile):                               []byte("0123456789abcdefMP4TEST"),
		filepath.Join(tmp, "videos", layVideo9x16File):                                []byte("0123456789LAY916MP4TEST"),
		filepath.Join(tmp, "videos", layVideo1x1File):                                 []byte("0123456789LAY101MP4TEST"),
		filepath.Join(tmp, "public", redlandPosterFile):                              []byte("JPEGDATA"),
		filepath.Join(tmp, "public", "redland", "manifest.json"):                     []byte(`{"title":"红土之上"}`),
		filepath.Join(tmp, "public", "redland", "music", "m1_city_rain.mp3"):         []byte("MP3_TEST_BYTES"),
		filepath.Join(tmp, "public", "redland", "keyframes", "s01_thumb.jpg"):        []byte("THUMB01"),
		filepath.Join(tmp, "public", "redland", "keyframes", "s64.jpg"):              []byte("FULL64"),
		filepath.Join(tmp, "public", "looking_at_you", "poster.jpg"):                 []byte("LAYPOSTER"),
		filepath.Join(tmp, "public", "looking_at_you", "manifest.json"):              []byte(`{"title":"我看着你"}`),
		filepath.Join(tmp, "public", "looking_at_you", "music", "master_wokan_zhe_ni.mp3"): []byte("LAYMP3BYTES"),
		filepath.Join(tmp, "public", "looking_at_you", "keyframes", "s27a.jpg"):      []byte("LAY27A"),
		filepath.Join(tmp, "public", "looking_at_you", "keyframes", "ref_girl_thumb.jpg"): []byte("LAYGIRL"),
	}
	for p, data := range files {
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return tmp
}

func TestWatchRedlandPublicRoutes(t *testing.T) {
	h := NewHandler(setupShareTestDir(t))

	t.Run("html css js and manifest ok", func(t *testing.T) {
		for _, tc := range []struct {
			path, want string
		}{
			{"/watch/redland", "红土之上，再次相信爱"},
			{"/watch/redland", "tokenStatsSection"},
			{"/watch/redland/", "红土之上，再次相信爱"},
			{"/watch/redland/style.css", ".shot-grid"},
			{"/watch/redland/style.css", ".tok-table"},
			{"/watch/redland/app.js", "renderShots"},
			{"/watch/redland/app.js", "renderTokenStats"},
			{"/watch/redland/manifest.json", `"title":"红土之上"`},
		} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s code=%d want 200", tc.path, rec.Code)
			}
			if !strings.Contains(rec.Body.String(), tc.want) {
				t.Fatalf("%s missing %q", tc.path, tc.want)
			}
		}
	})

	t.Run("video and music range 206 plus download", func(t *testing.T) {
		for _, path := range []string{"/watch/redland/video.mp4", "/watch/redland/music/m1_city_rain.mp3"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Range", "bytes=0-3")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusPartialContent || len(rec.Body.Bytes()) != 4 {
				t.Fatalf("%s range code=%d len=%d", path, rec.Code, rec.Body.Len())
			}

			dlRec := httptest.NewRecorder()
			h.ServeHTTP(dlRec, httptest.NewRequest(http.MethodHead, path+"?download=1", nil))
			if dlRec.Code != http.StatusOK || !strings.Contains(dlRec.Header().Get("Content-Disposition"), "attachment") {
				t.Fatalf("%s download code=%d disp=%q", path, dlRec.Code, dlRec.Header().Get("Content-Disposition"))
			}
		}
	})

	t.Run("keyframes poster and strict whitelist", func(t *testing.T) {
		for _, p := range []string{"/watch/redland/poster.jpg", "/watch/redland/keyframes/s01_thumb.jpg", "/watch/redland/keyframes/s64.jpg"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("%s code=%d want 200", p, rec.Code)
			}
		}
		for _, bad := range []string{
			"/watch/other",
			"/watch/redland/keyframes/s00.jpg",
			"/watch/redland/keyframes/s65.jpg",
			"/watch/redland/keyframes/s01.png",
			"/watch/redland/keyframes/../poster.jpg",
			"/watch/redland/music/evil.mp3",
			"/watch/redland/../videos/secret.mp4",
		} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
			if rec.Code != http.StatusNotFound {
				t.Fatalf("bad path %s code=%d want 404", bad, rec.Code)
			}
		}
		postRec := httptest.NewRecorder()
		h.ServeHTTP(postRec, httptest.NewRequest(http.MethodPost, "/watch/redland", nil))
		if postRec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("POST code=%d want 405", postRec.Code)
		}
	})
}

func TestWatchLookingAtYouPublicRoutes(t *testing.T) {
	h := NewHandler(setupShareTestDir(t))
	for _, tc := range []struct{ path, want string }{
		{"/watch/looking-at-you", "我看着你"},
		{"/watch/looking-at-you/", "tokenStatsSection"},
		{"/watch/looking-at-you/style.css", ".shot-grid"},
		{"/watch/looking-at-you/app.js", "renderTokenStats"},
		{"/watch/looking-at-you/manifest.json", `"title":"我看着你"`},
		{"/watch/looking-at-you/poster.jpg", "LAYPOSTER"},
		{"/watch/looking-at-you/keyframes/s27a.jpg", "LAY27A"},
		{"/watch/looking-at-you/keyframes/ref_girl_thumb.jpg", "LAYGIRL"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.want) {
			t.Fatalf("%s code=%d want 200 containing %q", tc.path, rec.Code, tc.want)
		}
	}
	for _, path := range []string{"/watch/looking-at-you/video_9x16.mp4", "/watch/looking-at-you/video_1x1.mp4", "/watch/looking-at-you/music/master_wokan_zhe_ni.mp3"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Range", "bytes=0-3")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusPartialContent || len(rec.Body.Bytes()) != 4 {
			t.Fatalf("%s range code=%d len=%d", path, rec.Code, rec.Body.Len())
		}
	}
	for _, bad := range []string{"/watch/looking-at-you/keyframes/s28.jpg", "/watch/looking-at-you/music/hack.mp3", "/watch/looking-at-you/../videos/x.mp4"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, bad, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("bad path %s code=%d want 404", bad, rec.Code)
		}
	}
}
