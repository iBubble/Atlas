// 纯文本/源代码/配置文件与 ZIP 压缩包前端离线解析模块
import {
  classifyFile, decodeBufferSmart, estimateDocTokens, getFileExt,
  loadJSZip, MAX_FILE_BYTES, parseIndexSpec, truncateDocText,
} from "/doc-utils.js";

let nextTextId = 1;
let nextZipId = 1;
const DEFAULT_MAX_LINES = 400;
const MAX_LINES_LIMIT = 2000;

const LANG_MAP = {
  py: "python", go: "go", js: "javascript", mjs: "javascript", cjs: "javascript",
  ts: "typescript", tsx: "tsx", jsx: "jsx", rs: "rust", java: "java", c: "c",
  cpp: "cpp", cc: "cpp", h: "c", hpp: "cpp", sh: "bash", bash: "bash", zsh: "zsh",
  json: "json", jsonl: "json", yaml: "yaml", yml: "yaml", xml: "xml", html: "html",
  htm: "html", css: "css", scss: "scss", sql: "sql", md: "markdown", markdown: "markdown",
  toml: "toml", ini: "ini", conf: "ini", env: "dotenv", svg: "xml",
};

function inspectStructuredHint(ext, rawText) {
  if (ext !== "json") return "";
  try {
    const parsed = JSON.parse(rawText);
    if (Array.isArray(parsed)) return `JSON 数组 (${parsed.length} 项)`;
    if (parsed && typeof parsed === "object") {
      const keys = Object.keys(parsed);
      return `JSON 对象 (${keys.length} 个顶层键: ${keys.slice(0, 8).join(", ")}${keys.length > 8 ? "..." : ""})`;
    }
  } catch (_) {
    return "JSON 格式语法解析未通过（将按原始文本送入）";
  }
  return "";
}

export async function extractTextFile(file, opts = {}) {
  if (!file) throw new Error("未选择文本文件");
  if ((file.size || 0) > MAX_FILE_BYTES) throw new Error(`${file.name} 超过 200MB 上限`);
  const readLimit = Math.min(file.size || 0, 8 * 1024 * 1024);
  const sliceBlob = readLimit < (file.size || 0) ? file.slice(0, readLimit) : file;
  const u8 = new Uint8Array(await sliceBlob.arrayBuffer());
  const { text: decoded, encoding } = decodeBufferSmart(u8);
  const allLines = decoded.replace(/\r\n?/g, "\n").split("\n");
  const totalLines = allLines.length;
  const lineRange = String(opts.lineRange || "").trim();
  const tailMode = opts.tailMode === true;

  let indices;
  let pagesTruncated = false;
  let rangeLabel = "";
  if (tailMode && !lineRange) {
    const start = Math.max(1, totalLines - 299);
    indices = Array.from({ length: totalLines - start + 1 }, (_, i) => start + i);
    rangeLabel = `${start}-${totalLines}`;
    pagesTruncated = start > 1;
  } else {
    const spec = parseIndexSpec(lineRange, totalLines, DEFAULT_MAX_LINES, MAX_LINES_LIMIT);
    indices = spec.indices;
    pagesTruncated = spec.truncated || (!lineRange && totalLines > indices.length);
    rangeLabel = spec.label;
  }

  const pickedText = indices.map(n => allLines[n - 1] ?? "").join("\n");
  const { text, truncated } = truncateDocText(pickedText);
  const ext = getFileExt(file.name);
  const lang = LANG_MAP[ext] || ext || "text";
  const summary = readLimit === (file.size || 0) ? inspectStructuredHint(ext, decoded) : `大文件预览截取前 ${(readLimit >> 20)}MB`;

  return {
    id: opts.id || `txt_${nextTextId++}`,
    kind: "text",
    format: lang,
    encoding,
    name: file.name,
    file,
    origSize: file.size || u8.length,
    totalLines,
    lineRange,
    tailMode,
    selectedLabel: rangeLabel,
    pagesTruncated,
    summary,
    text,
    textChars: text.length,
    textTruncated: truncated,
    images: [],
    estTokens: estimateDocTokens(text.length, []),
  };
}

function isIgnoredZipEntry(path) {
  return /(^|\/)(__MACOSX|\.git|node_modules|\.DS_Store)(\/|$)/i.test(path);
}

export async function extractZipFile(file) {
  if (!file) throw new Error("未选择 ZIP 压缩包");
  if ((file.size || 0) > MAX_FILE_BYTES) throw new Error(`${file.name} 超过 200MB 上限`);
  const JSZip = await loadJSZip();
  const zip = await JSZip.loadAsync(await file.arrayBuffer());
  const entries = [];
  for (const [path, obj] of Object.entries(zip.files)) {
    if (obj.dir || isIgnoredZipEntry(path)) continue;
    const kind = classifyFile({ name: path, type: "" });
    const supported = kind !== "unknown" && kind !== "archive";
    const size = obj._data?.uncompressedSize ?? 0;
    entries.push({ path, name: path.split("/").pop() || path, kind, supported, size, selected: false });
  }
  entries.sort((a, b) => Number(b.supported) - Number(a.supported) || a.path.localeCompare(b.path));
  let autoCount = 0;
  for (const e of entries) {
    if (e.supported && e.kind !== "audio" && e.kind !== "video" && e.size <= 30 * 1024 * 1024 && autoCount < 8) {
      e.selected = true;
      autoCount += 1;
    }
  }
  return {
    id: `zip_${nextZipId++}`,
    kind: "archive",
    name: file.name,
    file,
    zip,
    origSize: file.size || 0,
    entries,
  };
}

export async function materializeZipEntries(zipItem, selectedPaths) {
  const out = [];
  for (const p of selectedPaths) {
    const obj = zipItem?.zip?.file(p);
    if (!obj) continue;
    const blob = await obj.async("blob");
    const name = p.split("/").pop() || p;
    out.push(new File([blob], name, { type: blob.type || "" }));
  }
  return out;
}
