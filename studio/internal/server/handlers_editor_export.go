package server

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"srvor-studio/internal/editor"
	"srvor-studio/internal/storage"
	"srvor-studio/internal/tasks"
)

func (s *Server) handleEditorUploadBGM(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes)
	if err := r.ParseMultipartForm(16 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "上传音频解析失败: "+err.Error())
		return
	}
	file, hdr, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "请提供音频文件字段 file")
		return
	}
	defer file.Close()

	ext := strings.ToLower(filepath.Ext(hdr.Filename))
	if ext != ".wav" && ext != ".aac" && ext != ".m4a" && ext != ".ogg" {
		ext = ".mp3"
	}
	filename := fmt.Sprintf("bgm_%s%s", storage.NewID("m"), ext)
	dstPath, err := s.store.SafeMediaPath(id, filepath.Join("uploads", filename))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstPath), 0o755)
	out, err := os.Create(dstPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, copyErr := io.Copy(out, file)
	_ = out.Close()
	if copyErr != nil {
		writeError(w, http.StatusInternalServerError, copyErr.Error())
		return
	}

	bgm := &storage.BGMConfig{
		URL:      fmt.Sprintf("/media/%s/uploads/%s", id, filename),
		Filename: filename,
		Volume:   0.35,
		FadeOut:  true,
	}
	updated, err := s.store.UpdateProject(id, func(cur *storage.Project) error {
		cur.Editor.BGM = bgm
		return nil
	})
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bgm": bgm, "project": updated})
}

func (s *Server) handleEditorExport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	proj, err := s.store.GetProject(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	projDir, err := s.store.ProjectDir(id)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	t := s.tasks.Submit("export", "导出合成高清成片 MP4", map[string]any{
		"project_id": id,
	}, s.cfg.ExportTimeout, func(ctx context.Context) (map[string]any, error) {
		tid := tasks.TaskIDFromContext(ctx)
		latest, err := s.store.GetProject(id)
		if err != nil {
			return nil, err
		}
		opts := editor.RenderOptions{
			FFmpegBin:  s.cfg.FFmpegBin,
			FFprobeBin: s.cfg.FFprobeBin,
			FontDir:    s.cfg.FontDir,
			Threads:    8,
		}
		rec, err := editor.RenderProject(ctx, opts, projDir, latest.Editor, func(pct int, detail string) {
			s.tasks.SetProgress(tid, "exporting", "FFmpeg 合成渲染中", detail, pct)
		})
		if err != nil {
			return nil, err
		}
		rec.URL = fmt.Sprintf("/media/%s/exports/%s", id, rec.Filename)
		if rec.SRTURL != "" {
			rec.SRTURL = fmt.Sprintf("/media/%s/exports/%s", id, filepath.Base(rec.SRTURL))
		}
		if rec.ASSURL != "" {
			rec.ASSURL = fmt.Sprintf("/media/%s/exports/%s", id, filepath.Base(rec.ASSURL))
		}
		if _, err := s.store.UpdateProject(id, func(cur *storage.Project) error {
			cur.Editor.Exports = append([]storage.ExportRecord{rec}, cur.Editor.Exports...)
			return nil
		}); err != nil {
			return nil, err
		}
		return map[string]any{"export": rec}, nil
	})
	_ = proj
	writeJSON(w, http.StatusAccepted, map[string]any{"task_id": t.ID, "task": t})
}

func resolveActiveVideo(node storage.DesignNode) (storage.MediaAsset, bool) {
	for _, v := range node.Videos {
		if v.ID == node.ActiveVideoID {
			return v, true
		}
	}
	if len(node.Videos) > 0 {
		return node.Videos[len(node.Videos)-1], true
	}
	return storage.MediaAsset{}, false
}

func defaultSubtitle(id, kind, text string, start, end float64, size int, bold bool, color string, px, py float64, align string, bg bool) storage.SubtitleItem {
	return storage.SubtitleItem{
		ID: id, Kind: kind, Text: text, Start: start, End: end,
		FontFamily: "Noto Sans CJK SC", FontSize: size, Bold: bold,
		Color: color, Opacity: 1.0, OutlineColor: "#000000", OutlineWidth: 2.0, Shadow: 1.0,
		BGEnabled: bg, BGColor: "#000000", BGOpacity: 0.5,
		Align: align, PosX: px, PosY: py, FadeInMS: 200, FadeOutMS: 200,
	}
}
