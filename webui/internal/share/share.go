package share

import (
	"embed"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	redlandVideoFile  = "redland_love_story_20261205.mp4"
	redlandPosterFile = "redland_poster.jpg"

	layVideo9x16File = "wokan_zhe_ni_mtv_9x16.mp4"
	layVideo1x1File  = "wokan_zhe_ni_mtv_1x1.mp4"
)

var (
	//go:embed templates/watch_redland.html templates/watch_redland.css templates/watch_redland.js templates/watch_looking_at_you.html templates/watch_looking_at_you.css templates/watch_looking_at_you.js
	templateFS embed.FS

	publicMusicFiles = map[string]bool{
		"m1_city_rain.mp3":       true,
		"m2_redland_wind.mp3":    true,
		"m3_childhood_light.mp3": true,
		"m4_mudslide_rally.mp3":  true,
		"m5_rain_guardian.mp3":   true,
		"m6_believe_in_love.mp3": true,
	}
	keyframeNameRe = regexp.MustCompile(`^s(0[1-9]|[1-5][0-9]|6[0-4])(_thumb)?\.jpg$`)

	layMusicFiles = map[string]bool{
		"master_wokan_zhe_ni.mp3": true,
		"take1_vocal.mp3":         true,
		"take2_vocal.mp3":         true,
		"take3_vocal.mp3":         true,
		"double_bass_cadenza.mp3": true,
	}
	layKeyframeRe = regexp.MustCompile(`^(s(0[1-9]|1[0-9]|2[0-6]|27[ab])|ref_(boy|girl))(_thumb)?\.jpg$`)
)

// NewHandler serves dedicated public watch pages and whitelisted exhibition assets without requiring login.
func NewHandler(outputsDir string) http.Handler {
	htmlBytes := mustReadEmbed("templates/watch_redland.html")
	cssBytes := mustReadEmbed("templates/watch_redland.css")
	jsBytes := mustReadEmbed("templates/watch_redland.js")

	layHTML := mustReadEmbed("templates/watch_looking_at_you.html")
	layCSS := mustReadEmbed("templates/watch_looking_at_you.css")
	layJS := mustReadEmbed("templates/watch_looking_at_you.js")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")

		p := r.URL.Path
		switch {
		case p == "/watch/redland" || p == "/watch/redland/":
			serveEmbedded(w, r, "text/html; charset=utf-8", "no-cache", true, htmlBytes)
		case p == "/watch/redland/style.css":
			serveEmbedded(w, r, "text/css; charset=utf-8", "no-cache", false, cssBytes)
		case p == "/watch/redland/app.js":
			serveEmbedded(w, r, "text/javascript; charset=utf-8", "no-cache", false, jsBytes)
		case p == "/watch/redland/video.mp4":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "videos", redlandVideoFile), "红土之上_再次相信爱_AI电影完整版.mp4", "")
		case p == "/watch/redland/poster.jpg":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", redlandPosterFile), "", "public, max-age=86400")
		case p == "/watch/redland/manifest.json":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "redland", "manifest.json"), "", "no-cache")
		case strings.HasPrefix(p, "/watch/redland/music/"):
			name := strings.TrimPrefix(p, "/watch/redland/music/")
			if !publicMusicFiles[name] {
				http.NotFound(w, r)
				return
			}
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "redland", "music", name), name, "public, max-age=86400")
		case strings.HasPrefix(p, "/watch/redland/keyframes/"):
			name := strings.TrimPrefix(p, "/watch/redland/keyframes/")
			if !keyframeNameRe.MatchString(name) {
				http.NotFound(w, r)
				return
			}
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "redland", "keyframes", name), "", "public, max-age=86400")
		case p == "/watch/looking-at-you" || p == "/watch/looking-at-you/":
			serveEmbedded(w, r, "text/html; charset=utf-8", "no-cache", true, layHTML)
		case p == "/watch/looking-at-you/style.css":
			serveEmbedded(w, r, "text/css; charset=utf-8", "no-cache", false, layCSS)
		case p == "/watch/looking-at-you/app.js":
			serveEmbedded(w, r, "text/javascript; charset=utf-8", "no-cache", false, layJS)
		case p == "/watch/looking-at-you/video_9x16.mp4":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "videos", layVideo9x16File), "我看着你_MTV_9x16竖版完整版.mp4", "")
		case p == "/watch/looking-at-you/video_1x1.mp4":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "videos", layVideo1x1File), "我看着你_MTV_1x1方形完整版.mp4", "")
		case p == "/watch/looking-at-you/poster.jpg":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "looking_at_you", "poster.jpg"), "", "public, max-age=86400")
		case p == "/watch/looking-at-you/manifest.json":
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "looking_at_you", "manifest.json"), "", "no-cache")
		case strings.HasPrefix(p, "/watch/looking-at-you/music/"):
			name := strings.TrimPrefix(p, "/watch/looking-at-you/music/")
			if !layMusicFiles[name] {
				http.NotFound(w, r)
				return
			}
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "looking_at_you", "music", name), name, "public, max-age=86400")
		case strings.HasPrefix(p, "/watch/looking-at-you/keyframes/"):
			name := strings.TrimPrefix(p, "/watch/looking-at-you/keyframes/")
			if !layKeyframeRe.MatchString(name) {
				http.NotFound(w, r)
				return
			}
			serveWhitelistedFile(w, r, filepath.Join(outputsDir, "public", "looking_at_you", "keyframes", name), "", "public, max-age=86400")
		default:
			http.NotFound(w, r)
		}
	})
}

func mustReadEmbed(path string) []byte {
	data, err := templateFS.ReadFile(path)
	if err != nil {
		panic("failed to load embedded asset " + path + ": " + err.Error())
	}
	return data
}

func serveEmbedded(w http.ResponseWriter, r *http.Request, contentType, cacheCtrl string, denyFrame bool, data []byte) {
	if denyFrame {
		w.Header().Set("X-Frame-Options", "DENY")
	}
	w.Header().Set("Cache-Control", cacheCtrl)
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func serveWhitelistedFile(w http.ResponseWriter, r *http.Request, target, downloadName, cacheCtrl string) {
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if cacheCtrl != "" {
		w.Header().Set("Cache-Control", cacheCtrl)
	}
	if downloadName != "" {
		if dl := strings.TrimSpace(r.URL.Query().Get("download")); dl == "1" || strings.EqualFold(dl, "true") {
			if disp := mime.FormatMediaType("attachment", map[string]string{"filename": downloadName}); disp != "" {
				w.Header().Set("Content-Disposition", disp)
			}
		}
	}
	http.ServeFile(w, r, target)
}
