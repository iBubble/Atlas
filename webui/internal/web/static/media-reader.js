// 音视频客户端上传与 CPU 边车解析模块（支持实时上传进度、中止及参数重提取）
import { estimateDocTokens, MAX_FILE_BYTES } from "/doc-utils.js";

let nextMediaId = 1;

export function parseMediaFile(file, opts = {}) {
  if (!file) return Promise.reject(new Error("未选择音视频文件"));
  if ((file.size || 0) > MAX_FILE_BYTES) {
    return Promise.reject(new Error(`${file.name} 超过 200MB 上限`));
  }

  const maxFrames = Number.isFinite(Number(opts.maxFrames)) ? Number(opts.maxFrames) : 8;
  const frameMode = opts.frameMode === "scene" ? "scene" : "uniform";
  const timeRange = String(opts.timeRange || "").trim();
  const lang = ["zh", "en", "auto"].includes(opts.lang) ? opts.lang : "auto";
  const lossless = Boolean(opts.lossless);

  const fd = new FormData();
  fd.append("max_frames", String(maxFrames));
  fd.append("frame_mode", frameMode);
  fd.append("time_range", timeRange);
  fd.append("lang", lang);
  fd.append("lossless", lossless ? "true" : "false");
  fd.append("file", file, file.name);

  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("POST", "/api/chat/parse-media", true);
    xhr.withCredentials = true;

    const onAbort = () => xhr.abort();
    if (opts.signal) {
      if (opts.signal.aborted) return reject(new DOMException("已取消", "AbortError"));
      opts.signal.addEventListener("abort", onAbort, { once: true });
    }

    xhr.upload.onprogress = (ev) => {
      if (ev.lengthComputable && typeof opts.onProgress === "function") {
        const pct = Math.min(99, Math.round((ev.loaded / ev.total) * 100));
        opts.onProgress(pct < 99 ? `上传中 ${pct}%...` : "CPU 边车正在进行语音识别与关键帧抽取...");
      }
    };
    xhr.upload.onload = () => {
      if (typeof opts.onProgress === "function") {
        opts.onProgress("CPU 边车正在进行语音识别与关键帧抽取...");
      }
    };

    xhr.onerror = () => reject(new Error(`网络错误：无法上传 ${file.name}`));
    xhr.onabort = () => reject(new DOMException("已取消", "AbortError"));
    xhr.onload = () => {
      if (opts.signal) opts.signal.removeEventListener("abort", onAbort);
      let data = {};
      try { data = JSON.parse(xhr.responseText || "{}"); } catch (_) {}
      if (xhr.status === 401) {
        return reject(new Error("登录会话已过期，请刷新并重新登录"));
      }
      if (xhr.status < 200 || xhr.status >= 300) {
        return reject(new Error(data.error || `音视频解析失败 (HTTP ${xhr.status})`));
      }
      const keyframes = Array.isArray(data.keyframes) ? data.keyframes : [];
      const transcriptText = String(data.transcript_text || "");
      const previewUrl = opts.previewUrl || URL.createObjectURL(file);
      resolve({
        id: opts.id || `media_${nextMediaId++}`,
        kind: "media",
        mediaType: data.media_type === "video" ? "video" : "audio",
        name: file.name,
        file,
        origSize: file.size || 0,
        previewUrl,
        metadata: data.metadata || {},
        hasSpeech: Boolean(data.has_speech),
        transcriptSegments: Array.isArray(data.transcript_segments) ? data.transcript_segments : [],
        transcriptText,
        transcriptTruncated: Boolean(data.transcript_truncated),
        keyframes,
        maxFrames,
        frameMode,
        timeRange,
        lang,
        lossless,
        elapsedMs: data.elapsed_ms || 0,
        estTokens: estimateDocTokens(transcriptText.length, keyframes),
      });
    };
    xhr.send(fd);
  });
}
