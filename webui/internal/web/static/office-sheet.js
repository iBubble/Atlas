// Excel (.xlsx / .xls / .csv / .tsv / .ods) 深度解析：多工作表筛选、行范围裁剪、数值列统计与内嵌图片提取
import {
  decodeBufferSmart, escMdCell, estimateDocTokens, getFileExt, loadJSZip,
  loadXLSX, MAX_FILE_BYTES, optimizeEmbeddedImage, parseIndexSpec, truncateDocText,
} from "/doc-utils.js";

let nextSheetId = 1;
const DEFAULT_MAX_ROWS = 120;
const MAX_ROWS_LIMIT = 500;
const MAX_COLS_PER_SHEET = 40;

function trimEmptyRowsAndCols(rows) {
  let lastRow = -1;
  let maxCol = 0;
  for (let r = 0; r < rows.length; r++) {
    const row = rows[r] || [];
    let rowLast = -1;
    for (let c = 0; c < Math.min(row.length, MAX_COLS_PER_SHEET); c++) {
      if (String(row[c] ?? "").trim() !== "") rowLast = c;
    }
    if (rowLast >= 0) {
      lastRow = r;
      if (rowLast + 1 > maxCol) maxCol = rowLast + 1;
    }
  }
  if (lastRow < 0) return { rows: [], totalRows: 0, totalCols: 0 };
  const trimmed = rows.slice(0, lastRow + 1).map(r =>
    Array.from({ length: maxCol }, (_, c) => String(r?.[c] ?? "").trim())
  );
  return { rows: trimmed, totalRows: trimmed.length, totalCols: maxCol };
}

function summarizeNumericColumns(rows) {
  if (rows.length < 4) return [];
  const headers = rows[0];
  const stats = [];
  for (let c = 0; c < Math.min(headers.length, 16); c++) {
    const vals = [];
    for (let r = 1; r < rows.length; r++) {
      const raw = String(rows[r][c] || "").replace(/[,¥$￥%\s]/g, "");
      if (!raw || !/^-?\d+(?:\.\d+)?$/.test(raw)) continue;
      const num = Number(raw);
      if (Number.isFinite(num)) vals.push(num);
    }
    if (vals.length >= 3 && vals.length >= (rows.length - 1) * 0.45) {
      const sum = vals.reduce((a, b) => a + b, 0);
      const min = Math.min(...vals);
      const max = Math.max(...vals);
      const avg = sum / vals.length;
      const name = headers[c] || `列${c + 1}`;
      stats.push(`${name}(n=${vals.length}, 最小=${min}, 最大=${max}, 均值=${Number(avg.toFixed(2))}, 合计=${Number(sum.toFixed(2))})`);
    }
  }
  return stats;
}

function extractSheetComments(ws) {
  const notes = [];
  for (const [addr, cell] of Object.entries(ws || {})) {
    if (addr.startsWith("!") || !Array.isArray(cell?.c) || !cell.c.length) continue;
    const txt = cell.c.map(item => String(item.t || "").trim()).filter(Boolean).join("; ");
    if (txt) notes.push(`${addr}: ${txt}`);
    if (notes.length >= 20) break;
  }
  return notes;
}

function formatRowsMarkdown(rows, pickedIndices) {
  if (!pickedIndices.length) return "";
  const colCount = rows[0]?.length || 0;
  if (!colCount) return "";
  const headerIdx = pickedIndices[0] === 1 ? 0 : 0;
  const header = rows[headerIdx].map((v, i) => escMdCell(v) || `列${i + 1}`);
  const out = [`| 行 | ${header.join(" | ")} |`, `| --- | ${Array(colCount).fill("---").join(" | ")} |`];
  for (const rowNum of pickedIndices) {
    if (rowNum === 1 && headerIdx === 0) continue;
    const row = rows[rowNum - 1] || [];
    out.push(`| ${rowNum} | ${row.map(escMdCell).join(" | ")} |`);
  }
  return out.join("\n");
}

async function extractWorkbookMedia(u8, lossless) {
  if (u8.length < 4 || u8[0] !== 0x50 || u8[1] !== 0x4B) return [];
  try {
    const JSZip = await loadJSZip();
    const zip = await JSZip.loadAsync(u8);
    const entries = Object.keys(zip.files).filter(p => /^xl\/media\/.+\.(png|jpe?g|webp|gif|bmp)$/i.test(p)).slice(0, 6);
    const images = [];
    for (const path of entries) {
      const blob = await zip.file(path).async("blob");
      const opt = await optimizeEmbeddedImage(blob, path.split("/").pop(), lossless);
      if (opt) images.push(opt);
    }
    return images;
  } catch (_) {
    return [];
  }
}

export async function extractExcelFile(file, opts = {}) {
  if (!file) throw new Error("未选择表格文件");
  if ((file.size || 0) > MAX_FILE_BYTES) throw new Error(`${file.name} 超过 200MB 上限`);
  const XLSX = await loadXLSX();
  const ext = getFileExt(file.name);
  const u8 = new Uint8Array(await file.arrayBuffer());
  const rowRange = String(opts.rowRange || "").trim();
  const mode = opts.mode === "text" ? "text" : "both";
  const lossless = Boolean(opts.lossless);

  let wb;
  if (ext === "csv" || ext === "tsv") {
    const { text } = decodeBufferSmart(u8);
    wb = XLSX.read(text, { type: "string", raw: false, FS: ext === "tsv" ? "\t" : undefined });
  } else {
    wb = XLSX.read(u8, { type: "array", cellComments: true });
  }

  const allSheets = [];
  for (const name of wb.SheetNames || []) {
    const ws = wb.Sheets[name];
    const rawRows = XLSX.utils.sheet_to_json(ws, { header: 1, defval: "", raw: false });
    const { rows, totalRows, totalCols } = trimEmptyRowsAndCols(rawRows);
    const stats = summarizeNumericColumns(rows);
    const comments = extractSheetComments(ws);
    allSheets.push({ name, rows, totalRows, totalCols, stats, comments });
  }

  const nonEmptyNames = allSheets.filter(s => s.totalRows > 0).map(s => s.name);
  let selectedSheets = Array.isArray(opts.selectedSheets) && opts.selectedSheets.length
    ? opts.selectedSheets.filter(n => wb.SheetNames.includes(n))
    : (nonEmptyNames.length ? nonEmptyNames.slice(0, 5) : (wb.SheetNames || []).slice(0, 1));

  const sections = [];
  let rowsTruncated = false;
  for (const sh of allSheets) {
    if (!selectedSheets.includes(sh.name)) continue;
    if (!sh.totalRows) {
      sections.push(`### 工作表: ${sh.name}\n(空工作表)`);
      continue;
    }
    const spec = parseIndexSpec(rowRange, sh.totalRows, DEFAULT_MAX_ROWS, MAX_ROWS_LIMIT);
    if (spec.truncated || (!rowRange && sh.totalRows > spec.indices.length)) rowsTruncated = true;
    const headerNote = `### 工作表: ${sh.name} (共 ${sh.totalRows} 行 × ${sh.totalCols} 列 · 已选行 ${spec.label})`;
    const block = [headerNote];
    if (sh.stats.length) block.push(`> 全表数值列统计: ${sh.stats.join("；")}`);
    if (sh.comments.length) block.push(`> 单元格批注: ${sh.comments.join(" | ")}`);
    block.push(formatRowsMarkdown(sh.rows, spec.indices));
    sections.push(block.join("\n"));
  }

  const images = mode !== "text" ? await extractWorkbookMedia(u8, lossless) : [];
  const { text, truncated } = truncateDocText(sections.join("\n\n"));
  return {
    id: opts.id || `sheet_${nextSheetId++}`,
    kind: "excel",
    format: ext || "xlsx",
    name: file.name,
    file,
    origSize: file.size || u8.length,
    mode,
    lossless,
    rowRange,
    sheets: allSheets.map(s => ({ name: s.name, totalRows: s.totalRows, totalCols: s.totalCols })),
    selectedSheets,
    text,
    textChars: text.length,
    textTruncated: truncated,
    rowsTruncated,
    images,
    estTokens: estimateDocTokens(text.length, images),
  };
}
