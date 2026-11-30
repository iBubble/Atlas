package editor

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

func buildFFmpegArgs(fg FilterGraphResult, threads int, outPath string) []string {
	args := make([]string, 0, len(fg.InputArgs)+24)
	args = append(args, "-y", "-hide_banner", "-loglevel", "error")
	args = append(args, fg.InputArgs...)
	args = append(args,
		"-filter_complex", fg.FilterComplex,
		"-map", fg.VideoMap,
		"-map", fg.AudioMap,
		"-c:v", "libx264",
		"-preset", "fast",
		"-crf", "18",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac",
		"-b:a", "192k",
		"-threads", strconv.Itoa(threads),
		"-movflags", "+faststart",
		"-progress", "pipe:1",
		"-nostats",
		outPath,
	)
	return args
}

func runFFmpegWithProgress(
	ctx context.Context,
	ffmpegBin string,
	workDir string,
	args []string,
	totalDur float64,
	report func(pct int, detail string),
) error {
	cmd := exec.CommandContext(ctx, ffmpegBin, args...)
	cmd.Dir = workDir

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("创建 FFmpeg 标准输出管道失败: %w", err)
	}
	var stderrBuf tailBuffer
	stderrBuf.maxBytes = 8192
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 FFmpeg 失败: %w", err)
	}

	lastPct := 12
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "out_time_us=") && totalDur > 0 {
			raw := strings.TrimPrefix(line, "out_time_us=")
			if us, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && us >= 0 {
				sec := float64(us) / 1e6
				pct := 12 + int((sec/totalDur)*84.0)
				if pct > 96 {
					pct = 96
				}
				if pct > lastPct {
					lastPct = pct
					report(pct, fmt.Sprintf("正在合成编码 %.1fs / %.1fs", sec, totalDur))
				}
			}
		} else if line == "progress=end" && lastPct < 98 {
			lastPct = 98
			report(98, "正在封装 MP4 文件索引")
		}
	}

	if err := cmd.Wait(); err != nil {
		msg := strings.TrimSpace(stderrBuf.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("FFmpeg 合成失败: %s", msg)
	}
	return nil
}

type tailBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	maxBytes int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	_, _ = t.buf.Write(p)
	if t.maxBytes > 0 && t.buf.Len() > t.maxBytes {
		excess := t.buf.Len() - t.maxBytes
		data := t.buf.Bytes()[excess:]
		t.buf.Reset()
		_, _ = t.buf.Write(data)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buf.String()
}

var _ io.Writer = (*tailBuffer)(nil)

func newExportID() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("exp_%d_%s", time.Now().UTC().Unix(), hex.EncodeToString(b[:]))
}
