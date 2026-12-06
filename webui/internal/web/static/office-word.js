// Word (.docx / .doc) 深度结构化解析：保留标题层级、列表、Markdown 表格、批注与内嵌图片
import {
  allByLocal, attrLocal, childEls, decodeBufferSmart, escMdCell, estimateDocTokens,
  loadJSZip, loadXLSX, MAX_FILE_BYTES, optimizeEmbeddedImage, parseRelsMap, parseXml, truncateDocText,
} from "/doc-utils.js";

let nextWordId = 1;
const MAX_EMBEDDED_IMAGES = 12;

function extractParagraphText(pEl, rels, imageRefs, includeImageMark) {
  const parts = [];
  const walk = (node) => {
    for (const ch of node?.childNodes || []) {
      if (ch.nodeType !== 1) continue;
      const ln = ch.localName;
      if (ln === "t" || ln === "delText") {
        parts.push(ch.textContent || "");
      } else if (ln === "tab") {
        parts.push("\t");
      } else if (ln === "br" || ln === "cr") {
        parts.push("\n");
      } else if (ln === "blip" || ln === "imagedata") {
        const rid = attrLocal(ch, "embed") || attrLocal(ch, "id");
        const target = rid && rels.get(rid)?.path;
        if (target && !target.endsWith(".wmf") && !target.endsWith(".emf")) {
          let idx = imageRefs.indexOf(target);
          if (idx === -1) { imageRefs.push(target); idx = imageRefs.length - 1; }
          if (includeImageMark) parts.push(` [插图#${idx + 1}: ${target.split("/").pop()}] `);
        }
      } else {
        walk(ch);
      }
    }
  };
  walk(pEl);
  return parts.join("").replace(/[ \t]+\n/g, "\n").trim();
}

function getHeadingPrefix(pEl) {
  const pPr = childEls(pEl, "pPr")[0];
  if (!pPr) return "";
  const pStyle = childEls(pPr, "pStyle")[0];
  const val = (attrLocal(pStyle, "val") || "").toLowerCase();
  const m = /(?:heading|标题)\s*([1-6])/.exec(val);
  if (m) return "#".repeat(Number(m[1])) + " ";
  if (val === "title") return "# ";
  if (val === "subtitle") return "## ";
  if (childEls(pPr, "numPr").length) return "- ";
  return "";
}

function extractTableMarkdown(tblEl, rels, imageRefs, includeImageMark) {
  const rows = [];
  for (const tr of childEls(tblEl, "tr")) {
    const cells = [];
    for (const tc of childEls(tr, "tc")) {
      const cellLines = childEls(tc, "p")
        .map(p => extractParagraphText(p, rels, imageRefs, includeImageMark))
        .filter(Boolean);
      cells.push(escMdCell(cellLines.join(" / ")));
    }
    if (cells.length) rows.push(cells);
  }
  if (!rows.length) return "";
  const colCount = Math.max(...rows.map(r => r.length));
  const norm = rows.map(r => Array.from({ length: colCount }, (_, i) => r[i] ?? ""));
  const out = [`| ${norm[0].join(" | ")} |`, `| ${Array(colCount).fill("---").join(" | ")} |`];
  for (let i = 1; i < norm.length; i++) out.push(`| ${norm[i].join(" | ")} |`);
  return out.join("\n");
}

function extractXmlPlainLines(xmlStr) {
  if (!xmlStr) return [];
  const doc = parseXml(xmlStr);
  return allByLocal(doc, "p")
    .map(p => allByLocal(p, "t").map(t => t.textContent || "").join("").trim())
    .filter(Boolean);
}

async function extractDocxBytes(u8, file, mode, lossless) {
  const JSZip = await loadJSZip();
  const zip = await JSZip.loadAsync(u8);
  const docFile = zip.file("word/document.xml");
  if (!docFile) throw new Error(`${file.name} 缺少 word/document.xml，文件可能已损坏`);

  const docXml = await docFile.async("string");
  const relsXml = await zip.file("word/_rels/document.xml.rels")?.async("string");
  const rels = parseRelsMap(relsXml, "word");
  const doc = parseXml(docXml);
  const body = allByLocal(doc, "body")[0];
  if (!body) throw new Error(`${file.name} 正文为空`);

  const blocks = [];
  const coreXml = await zip.file("docProps/core.xml")?.async("string");
  if (coreXml) {
    const core = parseXml(coreXml);
    const title = allByLocal(core, "title")[0]?.textContent?.trim();
    const creator = allByLocal(core, "creator")[0]?.textContent?.trim();
    if (title || creator) blocks.push(`文档属性：${[title && `标题「${title}」`, creator && `作者 ${creator}`].filter(Boolean).join(" · ")}`);
  }

  const imageRefs = [];
  const includeImageMark = mode !== "text";
  let paraCount = 0, tableCount = 0;
  for (const child of childEls(body)) {
    if (child.localName === "p") {
      const txt = extractParagraphText(child, rels, imageRefs, includeImageMark);
      if (txt) {
        paraCount += 1;
        blocks.push(getHeadingPrefix(child) + txt);
      }
    } else if (child.localName === "tbl") {
      const mdTbl = extractTableMarkdown(child, rels, imageRefs, includeImageMark);
      if (mdTbl) {
        tableCount += 1;
        blocks.push(mdTbl);
      }
    }
  }

  const commentsXml = await zip.file("word/comments.xml")?.async("string");
  if (commentsXml) {
    const cDoc = parseXml(commentsXml);
    const comments = allByLocal(cDoc, "comment").map(c => {
      const author = c.getAttribute("w:author") || attrLocal(c, "author") || "审阅人";
      const txt = allByLocal(c, "t").map(t => t.textContent || "").join("").trim();
      return txt ? `- [${author}] ${txt}` : "";
    }).filter(Boolean);
    if (comments.length) blocks.push("## 文档批注\n" + comments.join("\n"));
  }

  const footXml = await zip.file("word/footnotes.xml")?.async("string");
  if (footXml) {
    const notes = extractXmlPlainLines(footXml).filter(s => s.length > 1);
    if (notes.length) blocks.push("## 脚注\n" + notes.slice(0, 30).map((n, i) => `${i + 1}. ${n}`).join("\n"));
  }

  const images = [];
  if (mode !== "text" && imageRefs.length) {
    for (const path of imageRefs.slice(0, MAX_EMBEDDED_IMAGES)) {
      const entry = zip.file(path);
      if (!entry) continue;
      const blob = await entry.async("blob");
      const opt = await optimizeEmbeddedImage(blob, path.split("/").pop(), lossless);
      if (opt) images.push(opt);
    }
  }

  const { text, truncated } = truncateDocText(blocks.join("\n\n"));
  return {
    id: optsId(null),
    kind: "word",
    format: "docx",
    name: file.name,
    file,
    origSize: file.size || u8.length,
    mode,
    lossless,
    text,
    textChars: text.length,
    textTruncated: truncated,
    paraCount,
    tableCount,
    totalEmbeddedImages: imageRefs.length,
    images,
    estTokens: estimateDocTokens(text.length, images),
  };
}
function optsId(id) { return id || `word_${nextWordId++}`; }

function decodeRtfText(rtf) {
  let out = String(rtf || "")
    .replace(/\{\\\*(?:[^{}]|\{[^{}]*\})*\}/g, "")
    .replace(/\\par\b|\\line\b/g, "\n")
    .replace(/\\tab\b/g, "\t")
    .replace(/\\u(-?\d+)\??/g, (_, n) => {
      const code = Number(n) < 0 ? Number(n) + 65536 : Number(n);
      return String.fromCharCode(code);
    })
    .replace(/\\'([0-9a-fA-F]{2})/g, (_, h) => String.fromCharCode(parseInt(h, 16)))
    .replace(/\\[a-zA-Z]+-?\d* ?/g, "")
    .replace(/[{}]/g, "");
  return out.replace(/\n{3,}/g, "\n\n").trim();
}

function cleanDocControlChars(raw) {
  return raw
    .replace(/\r\n?/g, "\n")
    .replace(/\x07/g, "\t")
    .replace(/\x13[^\x14\x15]*\x14/g, "")
    .replace(/[\x00-\x08\x0b\x0c\x0e-\x1f]/g, "")
    .replace(/\t+/g, " | ")
    .replace(/\n{3,}/g, "\n\n")
    .trim();
}

function parseOle2DocPieceTable(wordBuf, tableBuf) {
  if (!wordBuf || wordBuf.length < 0x1B0) return "";
  const dv = new DataView(wordBuf.buffer, wordBuf.byteOffset, wordBuf.byteLength);
  const flags = dv.getUint16(0x000A, true);
  if (flags & 0x0100) throw new Error("该 .doc 文档已加密，请先解除密码或另存为 .docx 后再上传");
  const ccpText = dv.getUint32(0x004C, true);
  const fcClx = dv.getUint32(0x01A2, true);
  const lcbClx = dv.getUint32(0x01A6, true);
  if (!tableBuf || fcClx + lcbClx > tableBuf.length || lcbClx < 6) return "";

  let pos = fcClx;
  const endClx = fcClx + lcbClx;
  while (pos < endClx && tableBuf[pos] === 0x01) {
    const grpLen = new DataView(tableBuf.buffer, tableBuf.byteOffset + pos + 1, 2).getInt16(0, true);
    pos += 3 + Math.max(0, grpLen);
  }
  if (pos + 5 > endClx || tableBuf[pos] !== 0x02) return "";
  const pcdtLen = new DataView(tableBuf.buffer, tableBuf.byteOffset + pos + 1, 4).getUint32(0, true);
  const plcStart = pos + 5;
  const plcEnd = Math.min(endClx, plcStart + pcdtLen);
  const pieceCount = Math.floor((plcEnd - plcStart - 4) / 12);
  if (pieceCount <= 0) return "";

  const tView = new DataView(tableBuf.buffer, tableBuf.byteOffset, tableBuf.byteLength);
  const cpBase = plcStart;
  const pcdBase = plcStart + (pieceCount + 1) * 4;
  const chunks = [];
  let charRead = 0;
  for (let i = 0; i < pieceCount; i++) {
    const cpStart = tView.getUint32(cpBase + i * 4, true);
    const cpEnd = tView.getUint32(cpBase + (i + 1) * 4, true);
    const charLen = Math.max(0, cpEnd - cpStart);
    if (!charLen) continue;
    const fc = tView.getUint32(pcdBase + i * 8 + 2, true);
    const is8Bit = Boolean(fc & 0x40000000);
    const offset = is8Bit ? ((fc & 0x3FFFFFFF) >> 1) : (fc & 0x3FFFFFFF);
    const byteLen = is8Bit ? charLen : charLen * 2;
    if (offset + byteLen <= wordBuf.length) {
      const slice = wordBuf.subarray(offset, offset + byteLen);
      chunks.push(is8Bit ? new TextDecoder("gb18030").decode(slice) : new TextDecoder("utf-16le").decode(slice));
    }
    charRead += charLen;
    if (ccpText > 0 && charRead >= ccpText + 256) break;
  }
  const full = chunks.join("");
  const mainBody = ccpText > 0 && full.length > ccpText ? full.slice(0, ccpText) : full;
  return cleanDocControlChars(mainBody);
}

async function extractLegacyDocBytes(u8, file) {
  if (u8.length >= 4 && u8[0] === 0x50 && u8[1] === 0x4B && u8[2] === 0x03 && u8[3] === 0x04) {
    return extractDocxBytes(u8, file, "both", false);
  }
  const headText = new TextDecoder("utf-8").decode(u8.subarray(0, 600)).trimStart();
  if (headText.startsWith("{\\rtf")) {
    const { text: rawRtf } = decodeBufferSmart(u8);
    const clean = decodeRtfText(rawRtf);
    const { text, truncated } = truncateDocText(clean);
    return buildPlainWordResult(file, u8.length, "doc-rtf", text, truncated);
  }
  if (/^(?:<!doctype|<html|<w:worddocument|mime-version:)/i.test(headText)) {
    const { text: htmlStr } = decodeBufferSmart(u8);
    const doc = new DOMParser().parseFromString(htmlStr, "text/html");
    const clean = (doc.body?.textContent || "").replace(/\n{3,}/g, "\n\n").trim();
    const { text, truncated } = truncateDocText(clean);
    return buildPlainWordResult(file, u8.length, "doc-html", text, truncated);
  }

  const XLSX = await loadXLSX();
  const cfb = XLSX.CFB.read(u8, { type: "array" });
  const wordEntry = XLSX.CFB.find(cfb, "/WordDocument");
  if (!wordEntry?.content) throw new Error(`无法解析 ${file.name}：未检测到有效的 WordDocument 流`);
  const wordBuf = new Uint8Array(wordEntry.content);
  const flags = new DataView(wordBuf.buffer, wordBuf.byteOffset, wordBuf.byteLength).getUint16(0x000A, true);
  const tableName = (flags & 0x0200) ? "/1Table" : "/0Table";
  const tableEntry = XLSX.CFB.find(cfb, tableName) || XLSX.CFB.find(cfb, "/1Table") || XLSX.CFB.find(cfb, "/0Table");
  const tableBuf = tableEntry?.content ? new Uint8Array(tableEntry.content) : null;

  let extracted = parseOle2DocPieceTable(wordBuf, tableBuf);
  if (!extracted) {
    throw new Error(`无法从旧版 ${file.name} 提取正文，建议另存为 .docx 或 PDF 后上传`);
  }
  const { text, truncated } = truncateDocText(extracted);
  return buildPlainWordResult(file, u8.length, "doc", text, truncated);
}

function buildPlainWordResult(file, origSize, format, text, truncated) {
  return {
    id: optsId(null),
    kind: "word",
    format,
    name: file.name,
    file,
    origSize,
    mode: "text",
    lossless: false,
    text,
    textChars: text.length,
    textTruncated: truncated,
    paraCount: text ? text.split(/\n+/).length : 0,
    tableCount: 0,
    totalEmbeddedImages: 0,
    images: [],
    estTokens: estimateDocTokens(text.length, []),
  };
}

export async function extractWordFile(file, opts = {}) {
  if (!file) throw new Error("未选择 Word 文件");
  if ((file.size || 0) > MAX_FILE_BYTES) throw new Error(`${file.name} 超过 200MB 上限`);
  const mode = opts.mode === "text" ? "text" : "both";
  const lossless = Boolean(opts.lossless);
  const u8 = new Uint8Array(await file.arrayBuffer());
  const isDocx = /\.docx$/i.test(file.name || "") || (u8[0] === 0x50 && u8[1] === 0x4B);
  const res = isDocx ? await extractDocxBytes(u8, file, mode, lossless) : await extractLegacyDocBytes(u8, file);
  if (opts.id) res.id = opts.id;
  return res;
}
