// 多格式文件前端解析公共工具：文件分类、离线库懒加载、编码探测、XML 遍历与图像压缩
export const MAX_FILE_BYTES = 200 * 1024 * 1024;
export const MAX_CHAT_REQUEST_BYTES = 200 * 1024 * 1024;
export const MAX_DOC_TEXT_CHARS = 24000;

const IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "webp", "gif", "bmp"]);
const WORD_EXTS = new Set(["docx", "doc"]);
const EXCEL_EXTS = new Set(["xlsx", "xls", "csv", "tsv", "ods"]);
const PPT_EXTS = new Set(["pptx", "ppt"]);
const AUDIO_EXTS = new Set(["mp3", "wav", "m4a", "ogg", "flac", "aac", "opus", "wma"]);
const VIDEO_EXTS = new Set(["mp4", "mov", "webm", "mkv", "avi", "m4v"]);
const TEXT_EXTS = new Set([
  "txt", "md", "markdown", "json", "jsonl", "yaml", "yml", "xml", "html", "htm",
  "css", "scss", "less", "js", "mjs", "cjs", "ts", "tsx", "jsx", "py", "go",
  "java", "c", "cpp", "cc", "h", "hpp", "rs", "rb", "php", "sh", "bash", "zsh",
  "sql", "log", "ini", "toml", "conf", "cfg", "env", "gitignore", "dockerfile",
  "makefile", "properties", "srt", "ass", "vtt", "svg",
]);

export const CHAT_FILE_ACCEPT = [
  "image/png", "image/jpeg", "image/webp", "image/gif", "image/bmp",
  "application/pdf", ".pdf",
  ".docx", ".doc", ".xlsx", ".xls", ".csv", ".tsv", ".ods", ".pptx", ".ppt",
  ".txt", ".md", ".markdown", ".json", ".jsonl", ".yaml", ".yml", ".xml", ".html", ".htm",
  ".css", ".js", ".ts", ".tsx", ".jsx", ".py", ".go", ".java", ".c", ".cpp", ".h",
  ".rs", ".sh", ".sql", ".log", ".ini", ".toml", ".conf", ".srt", ".ass", ".vtt", ".svg",
  "audio/*", ".mp3", ".wav", ".m4a", ".ogg", ".flac", ".aac", ".opus", ".wma",
  "video/*", ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v",
  "application/zip", ".zip",
].join(",");

export function getFileExt(name) {
  const m = /\.([a-z0-9]+)$/i.exec(String(name || "").trim());
  return m ? m[1].toLowerCase() : "";
}

export function classifyFile(file) {
  if (!file) return "unknown";
  const ext = getFileExt(file.name);
  const mime = String(file.type || "").toLowerCase();
  if (ext === "pdf" || mime === "application/pdf") return "pdf";
  if (IMAGE_EXTS.has(ext) || (mime.startsWith("image/") && ext !== "svg")) return "image";
  if (WORD_EXTS.has(ext)) return "word";
  if (EXCEL_EXTS.has(ext)) return "excel";
  if (PPT_EXTS.has(ext)) return "ppt";
  if (AUDIO_EXTS.has(ext) || mime.startsWith("audio/")) return "audio";
  if (VIDEO_EXTS.has(ext) || mime.startsWith("video/")) return "video";
  if (ext === "zip" || mime === "application/zip" || mime === "application/x-zip-compressed") return "archive";
  if (TEXT_EXTS.has(ext) || mime.startsWith("text/") || mime === "application/json" || mime === "application/xml") return "text";
  const base = String(file.name || "").trim().toLowerCase();
  if (base === "dockerfile" || base === "makefile" || base === ".gitignore" || base === ".env") return "text";
  return "unknown";
}

const scriptCache = new Map();
export function loadVendorScript(src, globalCheck) {
  if (globalCheck()) return Promise.resolve();
  if (scriptCache.has(src)) return scriptCache.get(src);
  const p = new Promise((resolve, reject) => {
    const s = document.createElement("script");
    s.src = src;
    s.async = true;
    s.onload = () => (globalCheck() ? resolve() : reject(new Error(`加载离线模块失败: ${src}`)));
    s.onerror = () => reject(new Error(`无法加载离线依赖: ${src}`));
    document.head.appendChild(s);
  });
  scriptCache.set(src, p);
  return p;
}

export async function loadJSZip() {
  await loadVendorScript("/vendor/jszip/jszip.min.js", () => typeof window.JSZip === "function");
  return window.JSZip;
}

export async function loadXLSX() {
  await loadVendorScript("/vendor/xlsx/xlsx.full.min.js", () => Boolean(window.XLSX?.read));
  return window.XLSX;
}

export function decodeBufferSmart(u8) {
  if (!u8 || !u8.length) return { text: "", encoding: "utf-8" };
  if (u8.length >= 2 && u8[0] === 0xFF && u8[1] === 0xFE) {
    return { text: new TextDecoder("utf-16le").decode(u8.subarray(2)), encoding: "utf-16le" };
  }
  if (u8.length >= 2 && u8[0] === 0xFE && u8[1] === 0xFF) {
    return { text: new TextDecoder("utf-16be").decode(u8.subarray(2)), encoding: "utf-16be" };
  }
  try {
    const text = new TextDecoder("utf-8", { fatal: true }).decode(u8);
    return { text: text.replace(/^\uFEFF/, ""), encoding: "utf-8" };
  } catch (_) {
    try {
      return { text: new TextDecoder("gb18030").decode(u8), encoding: "gb18030" };
    } catch (_2) {
      return { text: new TextDecoder("utf-8").decode(u8), encoding: "utf-8" };
    }
  }
}

export function parseIndexSpec(spec, total, defaultLimit, maxLimit) {
  const n = Math.max(0, Math.floor(Number(total) || 0));
  const raw = String(spec || "").trim().replace(/[，、；;]/g, ",").replace(/[—–~至到]/g, "-");
  if (!n) return { indices: [], truncated: false, label: "" };
  const limit = raw ? maxLimit : defaultLimit;
  let picked = [];
  if (!raw) {
    picked = Array.from({ length: Math.min(n, limit) }, (_, i) => i + 1);
    return { indices: picked, truncated: n > picked.length, label: formatRangeLabel(picked) };
  }
  const set = new Set();
  for (const seg of raw.split(",").map(s => s.trim()).filter(Boolean)) {
    const m = /^(\d+)\s*-\s*(\d+)$/.exec(seg);
    if (m) {
      let lo = Math.max(1, Math.min(n, Number(m[1])));
      let hi = Math.max(1, Math.min(n, Number(m[2])));
      if (Number(m[1]) > n && Number(m[2]) > n) continue;
      if (lo > hi) [lo, hi] = [hi, lo];
      for (let k = lo; k <= hi; k++) set.add(k);
    } else if (/^\d+$/.test(seg)) {
      const k = Number(seg);
      if (k >= 1 && k <= n) set.add(k);
    }
  }
  const sorted = Array.from(set).sort((a, b) => a - b);
  if (!sorted.length) throw new Error(`范围无效，请输入如 1-5 或 1,3,6（共 ${n} 项）`);
  const truncated = sorted.length > limit;
  const indices = truncated ? sorted.slice(0, limit) : sorted;
  return { indices, truncated, label: formatRangeLabel(indices) };
}

export function formatRangeLabel(nums) {
  if (!nums.length) return "";
  const parts = [];
  let s = nums[0], p = nums[0];
  for (let i = 1; i < nums.length; i++) {
    if (nums[i] === p + 1) { p = nums[i]; continue; }
    parts.push(s === p ? `${s}` : `${s}-${p}`);
    s = p = nums[i];
  }
  parts.push(s === p ? `${s}` : `${s}-${p}`);
  return parts.join(",");
}

export function parseXml(xmlText) {
  return new DOMParser().parseFromString(String(xmlText || ""), "application/xml");
}

export function childEls(node, localName) {
  const out = [];
  for (const ch of node?.childNodes || []) {
    if (ch.nodeType === 1 && (!localName || ch.localName === localName)) out.push(ch);
  }
  return out;
}

export function allByLocal(node, localName) {
  const out = [];
  const walk = (cur) => {
    for (const ch of cur?.childNodes || []) {
      if (ch.nodeType !== 1) continue;
      if (ch.localName === localName) out.push(ch);
      walk(ch);
    }
  };
  walk(node);
  return out;
}

export function attrLocal(el, name) {
  if (!el?.attributes) return "";
  for (const a of el.attributes) {
    if (a.localName === name || a.name === name) return a.value;
  }
  return "";
}

export function escMdCell(val) {
  return String(val ?? "").replace(/\|/g, "\\|").replace(/\r?\n+/g, " ").trim();
}

export function truncateDocText(text, limit = MAX_DOC_TEXT_CHARS) {
  const s = String(text || "");
  if (s.length <= limit) return { text: s, truncated: false };
  return { text: s.slice(0, limit) + "\n…[文档文本已达字符上限，可筛选页码/工作表/行范围精确读取]", truncated: true };
}

export function resolveZipRelPath(baseDir, target) {
  let clean = String(target || "").replace(/\\/g, "/");
  if (!clean || /^[a-z]+:\/\//i.test(clean)) return "";
  if (clean.startsWith("/")) return clean.replace(/^\/+/, "");
  const parts = (baseDir ? baseDir.split("/").filter(Boolean) : []).concat(clean.split("/"));
  const stack = [];
  for (const seg of parts) {
    if (!seg || seg === ".") continue;
    if (seg === "..") stack.pop();
    else stack.push(seg);
  }
  return stack.join("/");
}

export function parseRelsMap(relsXml, baseDir) {
  const map = new Map();
  if (!relsXml) return map;
  const doc = parseXml(relsXml);
  for (const rel of allByLocal(doc, "Relationship")) {
    const id = rel.getAttribute("Id");
    const target = rel.getAttribute("Target");
    const type = rel.getAttribute("Type") || "";
    const mode = rel.getAttribute("TargetMode") || "";
    if (!id || !target || mode === "External") continue;
    map.set(id, { path: resolveZipRelPath(baseDir, target), type });
  }
  return map;
}

const RASTER_IMAGE_EXTS = new Set(["png", "jpg", "jpeg", "webp", "gif", "bmp"]);
export async function optimizeEmbeddedImage(blob, name, lossless = false) {
  const ext = getFileExt(name);
  if (!RASTER_IMAGE_EXTS.has(ext)) return null;
  const maxSide = lossless ? 1920 : 1280;
  const quality = lossless ? 0.92 : 0.84;
  const objUrl = URL.createObjectURL(blob);
  try {
    const img = await new Promise((res, rej) => {
      const el = new Image();
      el.onload = () => res(el);
      el.onerror = rej;
      el.src = objUrl;
    });
    const w = img.naturalWidth || img.width || 0;
    const h = img.naturalHeight || img.height || 0;
    if (!w || !h) return null;
    // 跳过极小的装饰性小图标（如 16x16 分割线/圆点），减少无关视觉 Token 浪费
    if (w < 40 && h < 40) return null;
    const scale = Math.max(w, h) > maxSide ? maxSide / Math.max(w, h) : 1;
    const tw = Math.max(1, Math.round(w * scale));
    const th = Math.max(1, Math.round(h * scale));
    const canvas = document.createElement("canvas");
    canvas.width = tw;
    canvas.height = th;
    const ctx = canvas.getContext("2d");
    if (!ctx) return null;
    ctx.fillStyle = "#ffffff";
    ctx.fillRect(0, 0, tw, th);
    ctx.imageSmoothingEnabled = true;
    ctx.imageSmoothingQuality = "high";
    ctx.drawImage(img, 0, 0, tw, th);
    const outType = lossless && ext === "png" ? "image/png" : "image/jpeg";
    const url = canvas.toDataURL(outType, quality);
    canvas.width = 0;
    canvas.height = 0;
    const comma = url.indexOf(",");
    const imageBytes = comma >= 0 ? Math.round((url.length - comma - 1) * 0.75) : 0;
    return { name, url, width: tw, height: th, imageBytes };
  } catch (_) {
    return null;
  } finally {
    URL.revokeObjectURL(objUrl);
  }
}

export function estimateDocTokens(textLen, images = []) {
  let tok = Math.ceil(Math.max(0, textLen) * 0.75);
  for (const im of images) {
    tok += im?.width && im?.height ? Math.max(300, Math.ceil((im.width * im.height) / 1000)) : 1200;
  }
  return tok;
}
