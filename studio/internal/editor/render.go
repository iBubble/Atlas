package editor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"srvor-studio/internal/storage"
)

// RenderProject 执行离线视频拼接、转场、BGM 混音与硬字幕烧录，并生成 MP4/SRT/ASS 导出文件。
func RenderProject(
	ctx context.Context,
	opts RenderOptions,
	projectDir string,
	ep storage.EditorProject,
	onProgress func(pct int, detail string),
) (storage.ExportRecord, error) {
	report := func(pct int, detail string) {
		if onProgress != nil {
			onProgress(pct, detail)
		}
	}
	if strings.TrimSpace(projectDir) == "" {
		return storage.ExportRecord{}, errors.New("项目目录不能为空")
	}

	ffmpegBin := strings.TrimSpace(opts.FFmpegBin)
	if ffmpegBin == "" {
		ffmpegBin = "/usr/bin/ffmpeg"
	}
	ffprobeBin := strings.TrimSpace(opts.FFprobeBin)
	if ffprobeBin == "" {
		ffprobeBin = "/usr/bin/ffprobe"
	}
	threads := opts.Threads
	if threads <= 0 {
		threads = 8
	}

	report(5, "正在探测启用的视频片段")
	clips, err := collectPreparedClips(ctx, ffprobeBin, projectDir, ep.Clips)
	if err != nil {
		return storage.ExportRecord{}, err
	}

	var bgmPath string
	if ep.BGM != nil && (strings.TrimSpace(ep.BGM.URL) != "" || strings.TrimSpace(ep.BGM.Filename) != "") {
		if resolved, ok := resolveMediaPath(projectDir, ep.BGM.URL, ep.BGM.Filename); ok {
			bgmPath = resolved
		}
	}

	var voicePath string
	if ep.Voiceover != nil && ep.Voiceover.Enabled && (strings.TrimSpace(ep.Voiceover.URL) != "" || strings.TrimSpace(ep.Voiceover.Filename) != "") {
		if resolved, ok := resolveMediaPath(projectDir, ep.Voiceover.URL, ep.Voiceover.Filename); ok {
			voicePath = resolved
		}
	}

	exportsDir := filepath.Join(projectDir, "exports")
	if err := os.MkdirAll(exportsDir, 0o755); err != nil {
		return storage.ExportRecord{}, fmt.Errorf("创建导出目录失败: %w", err)
	}

	exportID := newExportID()
	mp4Name := exportID + ".mp4"
	srtName := exportID + ".srt"
	assName := exportID + ".ass"
	mp4Path := filepath.Join(exportsDir, mp4Name)
	srtPath := filepath.Join(exportsDir, srtName)
	assPath := filepath.Join(exportsDir, assName)

	srtContent := BuildSRT(ep)
	assContent := BuildASS(ep)
	if err := os.WriteFile(srtPath, []byte(srtContent), 0o644); err != nil {
		return storage.ExportRecord{}, fmt.Errorf("写入 SRT 字幕文件失败: %w", err)
	}
	if err := os.WriteFile(assPath, []byte(assContent), 0o644); err != nil {
		return storage.ExportRecord{}, fmt.Errorf("写入 ASS 字幕文件失败: %w", err)
	}

	workDir, err := os.MkdirTemp("", "srvor-editor-*")
	if err != nil {
		return storage.ExportRecord{}, fmt.Errorf("创建临时渲染目录失败: %w", err)
	}
	defer os.RemoveAll(workDir)

	var assFilter string
	if len(collectValidSubtitles(ep.Subtitles)) > 0 {
		workASS := filepath.Join(workDir, "subtitles.ass")
		if err := os.WriteFile(workASS, []byte(assContent), 0o644); err != nil {
			return storage.ExportRecord{}, fmt.Errorf("写入临时 ASS 文件失败: %w", err)
		}
		assFilter = buildASSFilterExpr("subtitles.ass", opts.FontDir)
	}

	fg, err := BuildFilterGraphWithAudio(ep, clips, bgmPath, voicePath, assFilter)
	if err != nil {
		return storage.ExportRecord{}, err
	}

	report(12, "正在执行 FFmpeg 视频合成与字幕烧录")
	args := buildFFmpegArgs(fg, threads, mp4Path)
	if err := runFFmpegWithProgress(ctx, ffmpegBin, workDir, args, fg.TotalDuration, report); err != nil {
		return storage.ExportRecord{}, err
	}

	info, err := os.Stat(mp4Path)
	if err != nil || info.Size() == 0 {
		return storage.ExportRecord{}, errors.New("导出的 MP4 文件缺失或为空")
	}

	finalDur := fg.TotalDuration
	if outProbe, probeErr := ProbeMedia(ctx, ffprobeBin, mp4Path); probeErr == nil && outProbe.Duration > 0 {
		finalDur = outProbe.Duration
	}
	report(100, "视频导出完成")

	projID := filepath.Base(filepath.Clean(projectDir))
	prefix := "/media/projects/" + projID + "/exports/"
	return storage.ExportRecord{
		ID:        exportID,
		URL:       prefix + mp4Name,
		Filename:  mp4Name,
		SRTURL:    prefix + srtName,
		ASSURL:    prefix + assName,
		Duration:  finalDur,
		SizeBytes: info.Size(),
		CreatedAt: time.Now().UTC(),
	}, nil
}

func collectPreparedClips(ctx context.Context, ffprobeBin, projectDir string, src []storage.EditorClip) ([]preparedClip, error) {
	out := make([]preparedClip, 0, len(src))
	for _, c := range src {
		if !c.Enabled {
			continue
		}
		path, ok := resolveMediaPath(projectDir, c.VideoURL, c.Filename)
		if !ok {
			continue
		}
		probe, err := ProbeMedia(ctx, ffprobeBin, path)
		if err != nil {
			return nil, fmt.Errorf("探测片段 %s 失败: %w", c.Title, err)
		}
		prep, err := prepareClip(path, probe, c)
		if err != nil {
			return nil, err
		}
		out = append(out, prep)
	}
	if len(out) == 0 {
		return nil, errors.New("未找到已启用且文件存在的有效视频片段")
	}
	return out, nil
}
