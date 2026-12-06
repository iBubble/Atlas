package proxy

import (
	"fmt"
	"net/http"
	"strings"

	"srvor-webui/internal/voiceclone"
)

// SetVoiceCloneClient attaches the AI voiceprint learning and singing voice clone service (:29110).
func (p *MusicProxy) SetVoiceCloneClient(c *voiceclone.Client) { p.voiceClone = c }

// HandleVoices serves /api/music/voices and /api/music/voices/... endpoints.
func (p *MusicProxy) HandleVoices(w http.ResponseWriter, r *http.Request) {
	if p.voiceClone == nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "未配置 AI 声纹克隆服务"})
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/music/voices")
	sub = strings.TrimPrefix(sub, "/")

	switch {
	case sub == "" && r.Method == http.MethodGet:
		items, err := p.voiceClone.ListVoices(r.Context())
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		if items == nil {
			items = []voiceclone.VoiceProfile{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"voices": items})

	case sub == "learn" && r.Method == http.MethodPost:
		uploadLimit := max(p.maxBytes, 100<<20)
		r.Body = http.MaxBytesReader(w, r.Body, uploadLimit)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "音频解析失败或超出大小限制"})
			return
		}
		files, err := readMultipartFilesWithLimit(r, "audio", 1, uploadLimit)
		if err != nil || len(files) == 0 {
			msg := "请上传要学习声纹的人声音频文件（字段名 audio）"
			if err != nil {
				msg = err.Error()
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg})
			return
		}
		name := strings.TrimSpace(r.FormValue("name"))
		prof, err := p.voiceClone.LearnVoice(r.Context(), files[0].Data, files[0].Name, name)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"voice": prof})

	case strings.HasSuffix(sub, "/sample") && r.Method == http.MethodGet:
		vid := strings.TrimSuffix(sub, "/sample")
		vid = strings.TrimSpace(vid)
		wav, err := p.voiceClone.FetchSample(r.Context(), vid)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`inline; filename="%s.wav"`, vid))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(wav)

	case sub != "" && !strings.Contains(sub, "/") && r.Method == http.MethodDelete:
		if err := p.voiceClone.DeleteVoice(r.Context(), sub); err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": sub})

	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "不支持的声纹接口路径或方法"})
	}
}
