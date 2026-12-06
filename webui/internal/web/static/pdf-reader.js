import * as pdfjsLib from "/vendor/pdfjs/pdf.min.mjs";

pdfjsLib.GlobalWorkerOptions.workerSrc = "/vendor/pdfjs/pdf.worker.min.mjs";

export const MAX_PDF_BYTES = 200 * 1024 * 1024;
export const DEFAULT_MAX_IMAGE_PAGES = 10;
export const MAX_IMAGE_PAGES_LIMIT = 16;
export const MAX_TEXT_ONLY_PAGES = 60;
export const MAX_EXTRACT_CHARS = 24000;

let nextPdfId = 1;

function formatPageLabel(pages) {
  if (!pages.length) return "";
  const groups = [];
  let start = pages[0], prev = pages[0];
  for (let i = 1; i < pages.length; i++) {
    if (pages[i] === prev + 1) { prev = pages[i]; continue; }
    groups.push(start === prev ? `${start}` : `${start}-${prev}`);
    start = prev = pages[i];
  }
  groups.push(start === prev ? `${start}` : `${start}-${prev}`);
  return groups.join(",");
}

export function parsePageSpec(spec, totalPages, maxCount) {
  const total = Math.max(0, Math.floor(Number(totalPages) || 0));
  const limit = Math.max(1, Math.floor(Number(maxCount) || DEFAULT_MAX_IMAGE_PAGES));
  const raw = String(spec || "").trim()
    .replace(/[，、；;]/g, ",")
    .replace(/[—–~至到]/g, "-");
  if (!total) return { pages: [], truncated: false, label: "" };
  if (!raw) {
    const count = Math.min(total, limit);
    const pages = Array.from({ length: count }, (_, i) => i + 1);
    return { pages, truncated: total > count, label: formatPageLabel(pages) };
  }
  const picked = new Set();
  for (const seg of raw.split(",").map(s => s.trim()).filter(Boolean)) {
    const m = /^(\d+)\s*-\s*(\d+)$/.exec(seg);
    if (m) {
      let lo = Math.max(1, Math.min(total, Number(m[1])));
      let hi = Math.max(1, Math.min(total, Number(m[2])));
      if (Number(m[1]) > total && Number(m[2]) > total) continue;
      if (lo > hi) [lo, hi] = [hi, lo];
      for (let p = lo; p <= hi; p++) picked.add(p);
    } else if (/^\d+$/.test(seg)) {
      const p = Number(seg);
      if (p >= 1 && p <= total) picked.add(p);
    }
  }
  const sorted = Array.from(picked).sort((a, b) => a - b);
  if (!sorted.length) throw new Error(`页码范围无效，请输入如 1-5 或 1,3,5-8（共 ${total} 页）`);
  const truncated = sorted.length > limit;
  const pages = truncated ? sorted.slice(0, limit) : sorted;
  return { pages, truncated, label: formatPageLabel(pages) };
}

async function extractPageText(page) {
  const tc = await page.getTextContent();
  const lines = [];
  let line = "", lastY = null;
  for (const item of tc.items || []) {
    const str = typeof item.str === "string" ? item.str : "";
    const y = Array.isArray(item.transform) ? item.transform[5] : null;
    if (lastY !== null && y !== null && Math.abs(y - lastY) > 4 && line.trim()) {
      lines.push(line.trim());
      line = "";
    }
    if (str) line += (line && !line.endsWith(" ") && !str.startsWith(" ") ? " " : "") + str;
    if (item.hasEOL && line.trim()) {
      lines.push(line.trim());
      line = "";
    }
    if (y !== null) lastY = y;
  }
  if (line.trim()) lines.push(line.trim());
  return lines.join("\n").replace(/\n{3,}/g, "\n\n").trim();
}

async function renderPageImage(page, lossless) {
  const vp1 = page.getViewport({ scale: 1 });
  const maxSide = lossless ? 2200 : 1440;
  const quality = lossless ? 0.92 : 0.84;
  const scale = Math.min(lossless ? 3.0 : 2.2, maxSide / Math.max(vp1.width, vp1.height, 1));
  const vp = page.getViewport({ scale });
  const w = Math.max(1, Math.round(vp.width));
  const h = Math.max(1, Math.round(vp.height));
  const canvas = document.createElement("canvas");
  canvas.width = w;
  canvas.height = h;
  const ctx = canvas.getContext("2d");
  if (!ctx) throw new Error("浏览器 Canvas 2D 不可用");
  ctx.fillStyle = "#ffffff";
  ctx.fillRect(0, 0, w, h);
  await page.render({ canvasContext: ctx, viewport: vp }).promise;
  const url = canvas.toDataURL("image/jpeg", quality);
  canvas.width = 0;
  canvas.height = 0;
  const comma = url.indexOf(",");
  const imageBytes = comma >= 0 ? Math.round((url.length - comma - 1) * 0.75) : 0;
  return { url, width: w, height: h, imageBytes };
}

export async function extractPdfFile(file, opts = {}) {
  if (!file) throw new Error("未选择 PDF 文件");
  if ((file.size || 0) > MAX_PDF_BYTES) throw new Error(`${file.name} 超过 200MB PDF 上限`);
  const mode = opts.mode === "text" || opts.mode === "image" ? opts.mode : "both";
  const pageRange = String(opts.pageRange || "").trim();
  const lossless = Boolean(opts.lossless);
  const maxCount = mode === "text" ? MAX_TEXT_ONLY_PAGES : (pageRange ? MAX_IMAGE_PAGES_LIMIT : DEFAULT_MAX_IMAGE_PAGES);

  const buf = await file.arrayBuffer();
  let pdfDoc;
  try {
    pdfDoc = await pdfjsLib.getDocument({
      data: new Uint8Array(buf),
      cMapUrl: "/vendor/pdfjs/cmaps/",
      cMapPacked: true,
      standardFontDataUrl: "/vendor/pdfjs/standard_fonts/",
      isEvalSupported: false,
      useSystemFonts: true,
    }).promise;
  } catch (err) {
    if (err?.name === "PasswordException") throw new Error(`${file.name} 已加密，请先解除密码后再上传`);
    throw new Error(`无法解析 ${file.name}：${err?.message || "文件可能已损坏"}`);
  }

  try {
    const totalPages = pdfDoc.numPages || 0;
    const specRes = parsePageSpec(pageRange, totalPages, maxCount);
    const pages = [];
    let totalTextChars = 0, textTruncated = false, totalImageBytes = 0, estTokens = 0;

    for (let i = 0; i < specRes.pages.length; i++) {
      const pageNum = specRes.pages[i];
      if (typeof opts.onProgress === "function") opts.onProgress(i + 1, specRes.pages.length, pageNum);
      const page = await pdfDoc.getPage(pageNum);
      let text = "", isScanned = false, img = null;
      if (mode !== "image") {
        const rawText = await extractPageText(page);
        if (!rawText) {
          isScanned = true;
        } else if (totalTextChars < MAX_EXTRACT_CHARS) {
          const remain = MAX_EXTRACT_CHARS - totalTextChars;
          if (rawText.length > remain) {
            text = rawText.slice(0, remain) + "…[文本已达上限截断]";
            totalTextChars += remain;
            textTruncated = true;
          } else {
            text = rawText;
            totalTextChars += rawText.length;
          }
        } else {
          textTruncated = true;
        }
      }
      if (mode !== "text") {
        img = await renderPageImage(page, lossless);
        totalImageBytes += img.imageBytes;
        estTokens += Math.ceil((img.width * img.height) / 1000);
      }
      page.cleanup();
      pages.push({ pageNum, text, isScanned, url: img?.url || "", width: img?.width || 0, height: img?.height || 0, imageBytes: img?.imageBytes || 0 });
    }
    estTokens += Math.ceil(totalTextChars * 0.75);
    return {
      id: opts.id || `pdf_${nextPdfId++}`, name: file.name, file, origSize: file.size || 0,
      totalPages, mode, pageRange, selectedPages: specRes.pages, selectedLabel: specRes.label,
      pagesTruncated: specRes.truncated, pages, totalTextChars, textTruncated, totalImageBytes, estTokens, lossless,
    };
  } finally {
    await pdfDoc.destroy();
  }
}
