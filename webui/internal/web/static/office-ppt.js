// PowerPoint (.pptx / .ppt) 深度解析：按真实顺序提取幻灯片正文、表格、图表数据、演讲者备注与内嵌图片
import {
  allByLocal, attrLocal, childEls, escMdCell, estimateDocTokens, loadJSZip,
  loadXLSX, MAX_FILE_BYTES, optimizeEmbeddedImage, parseIndexSpec, parseRelsMap, parseXml, truncateDocText,
} from "/doc-utils.js";

let nextPptId = 1;
const DEFAULT_MAX_SLIDES = 12;
const MAX_SLIDES_LIMIT = 24;
const MAX_PPT_IMAGES = 14;

function extractShapeParagraphs(node) {
  const lines = [];
  for (const p of allByLocal(node, "p")) {
    const pPr = childEls(p, "pPr")[0];
    const lvl = Number(pPr?.getAttribute("lvl") || 0);
    const txt = allByLocal(p, "t").map(t => t.textContent || "").join("").trim();
    if (!txt) continue;
    lines.push((lvl > 0 ? "  ".repeat(Math.min(lvl, 3)) + "- " : "") + txt);
  }
  return lines;
}

function extractPptTable(tblEl) {
  const rows = [];
  for (const tr of childEls(tblEl, "tr")) {
    const cells = childEls(tr, "tc").map(tc => escMdCell(extractShapeParagraphs(tc).join(" / ")));
    if (cells.length) rows.push(cells);
  }
  if (!rows.length) return "";
  const colCount = Math.max(...rows.map(r => r.length));
  const norm = rows.map(r => Array.from({ length: colCount }, (_, i) => r[i] ?? ""));
  const out = [`| ${norm[0].join(" | ")} |`, `| ${Array(colCount).fill("---").join(" | ")} |`];
  for (let i = 1; i < norm.length; i++) out.push(`| ${norm[i].join(" | ")} |`);
  return out.join("\n");
}

function extractChartDataSummary(chartXml) {
  const doc = parseXml(chartXml);
  const title = allByLocal(allByLocal(doc, "title")[0], "t").map(t => t.textContent || "").join("").trim();
  const seriesBlocks = [];
  for (const ser of allByLocal(doc, "ser")) {
    const name = allByLocal(allByLocal(ser, "tx")[0], "v").map(v => v.textContent || "").join("").trim()
      || allByLocal(allByLocal(ser, "tx")[0], "t").map(t => t.textContent || "").join("").trim()
      || `系列${seriesBlocks.length + 1}`;
    const cats = allByLocal(allByLocal(ser, "cat")[0], "v").map(v => (v.textContent || "").trim());
    const vals = allByLocal(allByLocal(ser, "val")[0], "v").map(v => (v.textContent || "").trim());
    if (!vals.length) continue;
    const pairs = vals.slice(0, 20).map((v, i) => `${cats[i] || `#${i + 1}`}=${v}`).join(", ");
    seriesBlocks.push(`- ${name}: ${pairs}${vals.length > 20 ? ` ...(共${vals.length}项)` : ""}`);
  }
  if (!seriesBlocks.length) return "";
  return `[图表数据${title ? `: ${title}` : ""}]\n${seriesBlocks.join("\n")}`;
}

async function getOrderedSlidePaths(zip) {
  const presXml = await zip.file("ppt/presentation.xml")?.async("string");
  const relsXml = await zip.file("ppt/_rels/presentation.xml.rels")?.async("string");
  if (presXml && relsXml) {
    const presDoc = parseXml(presXml);
    const rels = parseRelsMap(relsXml, "ppt");
    const paths = [];
    for (const sldId of allByLocal(presDoc, "sldId")) {
      const rid = attrLocal(sldId, "id");
      const path = rid && rels.get(rid)?.path;
      if (path && zip.file(path)) paths.push(path);
    }
    if (paths.length) return paths;
  }
  return Object.keys(zip.files)
    .filter(p => /^ppt\/slides\/slide\d+\.xml$/i.test(p))
    .sort((a, b) => Number(/\d+/.exec(a)?.[0] || 0) - Number(/\d+/.exec(b)?.[0] || 0));
}

async function extractPptxBytes(u8, file, opts) {
  const JSZip = await loadJSZip();
  const zip = await JSZip.loadAsync(u8);
  const slidePaths = await getOrderedSlidePaths(zip);
  if (!slidePaths.length) throw new Error(`${file.name} 未检测到任何幻灯片页面`);

  const mode = opts.mode === "text" ? "text" : "both";
  const lossless = Boolean(opts.lossless);
  const spec = parseIndexSpec(opts.pageRange, slidePaths.length, DEFAULT_MAX_SLIDES, MAX_SLIDES_LIMIT);

  const slides = [];
  let imageBudget = MAX_PPT_IMAGES;
  for (let i = 0; i < spec.indices.length; i++) {
    const slideNum = spec.indices[i];
    if (typeof opts.onProgress === "function") opts.onProgress(i + 1, spec.indices.length, slideNum);
    const slidePath = slidePaths[slideNum - 1];
    const slideXml = await zip.file(slidePath).async("string");
    const slideDoc = parseXml(slideXml);

    const textParts = [];
    const seenLine = new Set();
    for (const sp of allByLocal(slideDoc, "sp")) {
      for (const line of extractShapeParagraphs(sp)) {
        if (!seenLine.has(line)) { seenLine.add(line); textParts.push(line); }
      }
    }
    for (const tbl of allByLocal(slideDoc, "tbl")) {
      const md = extractPptTable(tbl);
      if (md) textParts.push(md);
    }

    const dir = slidePath.slice(0, slidePath.lastIndexOf("/"));
    const base = slidePath.slice(slidePath.lastIndexOf("/") + 1);
    const relsXml = await zip.file(`${dir}/_rels/${base}.rels`)?.async("string");
    const rels = parseRelsMap(relsXml, dir);

    let notes = "";
    const slideImages = [];
    for (const rel of rels.values()) {
      if (rel.type.includes("/notesSlide")) {
        const nXml = await zip.file(rel.path)?.async("string");
        if (nXml) {
          const nLines = extractShapeParagraphs(parseXml(nXml)).filter(l => !/^\d+$/.test(l));
          if (nLines.length) notes = nLines.join(" ");
        }
      } else if (rel.type.includes("/chart")) {
        const cXml = await zip.file(rel.path)?.async("string");
        const cSummary = cXml ? extractChartDataSummary(cXml) : "";
        if (cSummary) textParts.push(cSummary);
      } else if (mode !== "text" && imageBudget > 0 && rel.type.includes("/image")) {
        const entry = zip.file(rel.path);
        if (!entry) continue;
        const blob = await entry.async("blob");
        const opt = await optimizeEmbeddedImage(blob, rel.path.split("/").pop(), lossless);
        if (opt) { slideImages.push(opt); imageBudget -= 1; }
      }
    }
    if (notes) textParts.push(`[演讲者备注] ${notes}`);
    slides.push({ pageNum: slideNum, text: textParts.join("\n"), images: slideImages });
  }
  return finalizePptResult(file, u8.length, "pptx", slidePaths.length, spec, slides, mode, lossless, opts);
}

function finalizePptResult(file, origSize, format, totalSlides, spec, slides, mode, lossless, opts) {
  const blocks = slides.map(s => `--- 第 ${s.pageNum} 页 ---\n${s.text || "(纯图形/空白页)"}`);
  const { text, truncated } = truncateDocText(blocks.join("\n\n"));
  const allImages = [];
  for (const s of slides) {
    for (const im of s.images || []) allImages.push({ ...im, pageNum: s.pageNum });
  }
  return {
    id: opts.id || `ppt_${nextPptId++}`,
    kind: "ppt",
    format,
    name: file.name,
    file,
    origSize,
    mode,
    lossless,
    pageRange: String(opts.pageRange || "").trim(),
    totalSlides,
    selectedSlides: spec.indices,
    selectedLabel: spec.label,
    pagesTruncated: spec.truncated,
    slides,
    text,
    textChars: text.length,
    textTruncated: truncated,
    images: allImages,
    estTokens: estimateDocTokens(text.length, allImages),
  };
}

function parseLegacyPptRecords(buf) {
  const dv = new DataView(buf.buffer, buf.byteOffset, buf.byteLength);
  const slides = [];
  let current = [];
  const flushSlide = () => {
    if (current.length) { slides.push(current.join("\n")); current = []; }
  };
  const walk = (start, end, skipMaster) => {
    let pos = start;
    while (pos + 8 <= end) {
      const verInst = dv.getUint16(pos, true);
      const recType = dv.getUint16(pos + 2, true);
      const recLen = dv.getUint32(pos + 4, true);
      const bodyStart = pos + 8;
      const bodyEnd = Math.min(end, bodyStart + recLen);
      const isContainer = (verInst & 0x000F) === 0x000F;
      // 1016 = MainMasterContainer (跳过母版模板文字)
      if (isContainer) {
        const nextSkip = skipMaster || recType === 1016;
        if (recType === 1006 && !nextSkip) flushSlide(); // SlideContainer
        walk(bodyStart, bodyEnd, nextSkip);
      } else if (!skipMaster && bodyEnd > bodyStart) {
        if (recType === 4000) { // TextCharsAtom (UTF-16LE)
          const t = new TextDecoder("utf-16le").decode(buf.subarray(bodyStart, bodyEnd)).replace(/\r/g, "\n").trim();
          if (t && t !== "*") current.push(t);
        } else if (recType === 4008) { // TextBytesAtom (single-byte)
          const t = new TextDecoder("gb18030").decode(buf.subarray(bodyStart, bodyEnd)).replace(/\r/g, "\n").trim();
          if (t && t !== "*") current.push(t);
        }
      }
      pos = bodyEnd;
    }
  };
  walk(0, buf.length, false);
  flushSlide();
  return slides;
}

async function extractLegacyPptBytes(u8, file, opts) {
  if (u8.length >= 4 && u8[0] === 0x50 && u8[1] === 0x4B) {
    return extractPptxBytes(u8, file, opts);
  }
  const XLSX = await loadXLSX();
  const cfb = XLSX.CFB.read(u8, { type: "array" });
  const pptEntry = XLSX.CFB.find(cfb, "/PowerPoint Document");
  if (!pptEntry?.content) throw new Error(`无法解析 ${file.name}：未检测到有效的 PowerPoint Document 流`);
  const rawSlides = parseLegacyPptRecords(new Uint8Array(pptEntry.content));
  if (!rawSlides.length) throw new Error(`未能从旧版 ${file.name} 提取有效文本（可能为纯图或加密文档）`);
  const spec = parseIndexSpec(opts.pageRange, rawSlides.length, DEFAULT_MAX_SLIDES, MAX_SLIDES_LIMIT);
  const slides = spec.indices.map(n => ({ pageNum: n, text: rawSlides[n - 1], images: [] }));
  return finalizePptResult(file, u8.length, "ppt", rawSlides.length, spec, slides, "text", false, opts);
}

export async function extractPptFile(file, opts = {}) {
  if (!file) throw new Error("未选择 PowerPoint 文件");
  if ((file.size || 0) > MAX_FILE_BYTES) throw new Error(`${file.name} 超过 200MB 上限`);
  const u8 = new Uint8Array(await file.arrayBuffer());
  const isPptx = /\.pptx$/i.test(file.name || "") || (u8[0] === 0x50 && u8[1] === 0x4B);
  return isPptx ? extractPptxBytes(u8, file, opts) : extractLegacyPptBytes(u8, file, opts);
}
