// 多格式附件卡片渲染、重解析交互与大模型多模态上下文组装模块
const KIND_ICON = { word: "📝", excel: "📊", ppt: "📽️", text: "📃", archive: "🗜️", media: "🎬" };

export function fmtSize(bytes) {
  const n = Math.max(0, Number(bytes) || 0);
  if (n < 1024) return `${n}B`;
  if (n < 1024 * 1024) return `${Math.round(n / 1024)}KB`;
  return `${(n / (1024 * 1024)).toFixed(1)}MB`;
}

export function revokeAttachmentUrls(items) {
  for (const it of items || []) {
    if (it?.previewUrl) {
      try { URL.revokeObjectURL(it.previewUrl); } catch (_) {}
    }
  }
}

function renderImagesStrip(images, prefix, itemIdx, esc) {
  if (!images?.length) return "";
  return `<div class="pdf-page-thumbs">${images.map((im, ii) => {
    const tag = im.time_label ? `@${im.time_label}` : (im.pageNum ? `P${im.pageNum}` : `#${ii + 1}`);
    const title = im.time_label ? `关键帧 ${im.time_label}` : (im.name || `附图 ${ii + 1}`);
    return `<div class="pdf-page-chip"><img src="${im.url}" data-att-zoom="${prefix}:${itemIdx}:${ii}" title="${esc(title)}" /><span>${esc(tag)}</span><button type="button" data-att-delimg="${prefix}:${itemIdx}:${ii}" title="移除此图">×</button></div>`;
  }).join("")}</div>`;
}

function renderWordCard(d, idx, esc) {
  const meta = `${fmtSize(d.origSize)} · ${d.format.toUpperCase()} · ${d.paraCount} 段 / ${d.tableCount} 表 · ${d.textChars} 字${d.textTruncated ? " · 已截断" : ""}`;
  const modeCtrl = d.format === "docx" ? `<select data-doc-mode="${idx}"><option value="both" ${d.mode === "both" ? "selected" : ""}>图文混合 (${d.images.length}图)</option><option value="text" ${d.mode === "text" ? "selected" : ""}>仅文字</option></select>` : "";
  return `<div class="pdf-card">
    <div class="pdf-card-head">
      <div class="pdf-card-meta"><strong>${KIND_ICON.word} ${esc(d.name)}</strong><span>${meta}</span></div>
      <div class="pdf-card-controls">${modeCtrl}<button type="button" class="btn btn-sm btn-danger" data-doc-remove="${idx}">移除</button></div>
    </div>
    ${renderImagesStrip(d.images, "doc", idx, esc)}
    <details class="pdf-extract-box"><summary>预览提取结构文本 (${d.textChars} 字)</summary><div class="pdf-extract-text">${esc(d.text)}</div></details>
  </div>`;
}

function renderExcelCard(d, idx, esc) {
  const sheetChecks = d.sheets.map(s => {
    const checked = d.selectedSheets.includes(s.name) ? "checked" : "";
    return `<label class="sheet-pill"><input type="checkbox" data-sheet-check="${idx}" value="${esc(s.name)}" ${checked} />${esc(s.name)} (${s.totalRows}×${s.totalCols})</label>`;
  }).join("");
  const meta = `${fmtSize(d.origSize)} · ${d.sheets.length} 工作表 · 已选 ${d.selectedSheets.length} 表 · ${d.textChars} 字${d.rowsTruncated || d.textTruncated ? " · 已裁剪" : ""}`;
  return `<div class="pdf-card">
    <div class="pdf-card-head">
      <div class="pdf-card-meta"><strong>${KIND_ICON.excel} ${esc(d.name)}</strong><span>${meta}</span></div>
      <div class="pdf-card-controls">
        <input type="text" data-sheet-range="${idx}" value="${esc(d.rowRange || "")}" placeholder="行范围如 1-120" />
        <button type="button" class="btn btn-sm" data-sheet-apply="${idx}">应用</button>
        <button type="button" class="btn btn-sm btn-danger" data-doc-remove="${idx}">移除</button>
      </div>
    </div>
    ${d.sheets.length > 1 ? `<div class="sheet-pills">${sheetChecks}</div>` : ""}
    ${renderImagesStrip(d.images, "doc", idx, esc)}
    <details class="pdf-extract-box"><summary>预览 Markdown 表格与统计摘要 (${d.textChars} 字)</summary><div class="pdf-extract-text">${esc(d.text)}</div></details>
  </div>`;
}

function renderPptCard(d, idx, esc) {
  const meta = `${fmtSize(d.origSize)} · 共 ${d.totalSlides} 页 · 已选 ${esc(d.selectedLabel || "-")} · ${d.textChars} 字${d.pagesTruncated || d.textTruncated ? " · 已截断" : ""}`;
  const modeCtrl = d.format === "pptx" ? `<select data-ppt-mode="${idx}"><option value="both" ${d.mode === "both" ? "selected" : ""}>图文混合 (${d.images.length}图)</option><option value="text" ${d.mode === "text" ? "selected" : ""}>仅文字</option></select>` : "";
  return `<div class="pdf-card">
    <div class="pdf-card-head">
      <div class="pdf-card-meta"><strong>${KIND_ICON.ppt} ${esc(d.name)}</strong><span>${meta}</span></div>
      <div class="pdf-card-controls">
        ${modeCtrl}
        <input type="text" data-ppt-range="${idx}" value="${esc(d.pageRange || "")}" placeholder="页码如 1-8,12" />
        <button type="button" class="btn btn-sm" data-ppt-apply="${idx}">应用</button>
        <button type="button" class="btn btn-sm btn-danger" data-doc-remove="${idx}">移除</button>
      </div>
    </div>
    ${renderImagesStrip(d.images, "doc", idx, esc)}
    <details class="pdf-extract-box"><summary>预览幻灯片正文、图表与备注 (${d.textChars} 字)</summary><div class="pdf-extract-text">${esc(d.text)}</div></details>
  </div>`;
}

function renderTextCard(d, idx, esc) {
  const meta = `${fmtSize(d.origSize)} · ${d.format} · ${d.encoding} · 共 ${d.totalLines} 行 · 已选 ${esc(d.selectedLabel)} · ${d.textChars} 字${d.summary ? ` · ${d.summary}` : ""}`;
  return `<div class="pdf-card">
    <div class="pdf-card-head">
      <div class="pdf-card-meta"><strong>${KIND_ICON.text} ${esc(d.name)}</strong><span>${meta}</span></div>
      <div class="pdf-card-controls">
        <input type="text" data-txt-range="${idx}" value="${esc(d.lineRange || "")}" placeholder="行范围如 1-400" />
        <button type="button" class="btn btn-sm" data-txt-apply="${idx}">应用</button>
        <button type="button" class="btn btn-sm" data-txt-tail="${idx}">末尾300行</button>
        <button type="button" class="btn btn-sm btn-danger" data-doc-remove="${idx}">移除</button>
      </div>
    </div>
    <details class="pdf-extract-box"><summary>预览提取内容 (${d.textChars} 字)</summary><div class="pdf-extract-text">${esc(d.text)}</div></details>
  </div>`;
}

function renderZipCard(d, idx, esc) {
  const selCount = d.entries.filter(e => e.selected).length;
  const rows = d.entries.slice(0, 60).map((e, ei) => {
    const dis = e.supported ? "" : "disabled";
    const chk = e.selected ? "checked" : "";
    return `<label class="zip-entry ${e.supported ? "" : "is-unsupported"}"><input type="checkbox" data-zip-check="${idx}:${ei}" ${chk} ${dis} /><span>${esc(e.path)}</span><em>${e.supported ? `${e.kind} · ${fmtSize(e.size)}` : "不支持"}</em></label>`;
  }).join("");
  return `<div class="pdf-card">
    <div class="pdf-card-head">
      <div class="pdf-card-meta"><strong>${KIND_ICON.archive} ${esc(d.name)}</strong><span>${fmtSize(d.origSize)} · 共 ${d.entries.length} 个文件 · 已勾选 ${selCount} 项</span></div>
      <div class="pdf-card-controls">
        <button type="button" class="btn btn-primary btn-sm" data-zip-import="${idx}">导入所选 (${selCount})</button>
        <button type="button" class="btn btn-sm btn-danger" data-doc-remove="${idx}">移除</button>
      </div>
    </div>
    <div class="zip-entry-list">${rows}${d.entries.length > 60 ? `<div class="zip-more">仅列出前 60 个文件（共 ${d.entries.length} 个）</div>` : ""}</div>
  </div>`;
}

function renderMediaCard(m, idx, esc) {
  const md = m.metadata || {};
  const isVid = m.mediaType === "video";
  const specs = [
    fmtSize(m.origSize),
    md.duration_label ? `时长 ${md.duration_label}` : "",
    isVid && md.width ? `${md.width}×${md.height}${md.fps ? `@${md.fps}fps` : ""}` : "",
    m.hasSpeech ? `语音识别 ${m.transcriptText.length} 字` : "未检出人声对白",
    isVid ? `关键帧 ${m.keyframes.length} 张` : "",
  ].filter(Boolean).join(" · ");

  const player = isVid
    ? `<video class="media-preview-player" src="${m.previewUrl}" controls preload="metadata"></video>`
    : `<audio class="media-preview-audio" src="${m.previewUrl}" controls preload="metadata"></audio>`;
  const frameCtrl = isVid ? `
    <select data-media-frames="${idx}" title="抽取关键帧数">
      ${[4, 8, 12, 16].map(n => `<option value="${n}" ${m.maxFrames === n ? "selected" : ""}>${n} 帧</option>`).join("")}
    </select>
    <select data-media-fmode="${idx}" title="抽帧策略">
      <option value="uniform" ${m.frameMode === "uniform" ? "selected" : ""}>均匀采样</option>
      <option value="scene" ${m.frameMode === "scene" ? "selected" : ""}>场景关键帧</option>
    </select>` : "";

  return `<div class="pdf-card">
    <div class="pdf-card-head">
      <div class="pdf-card-meta"><strong>${isVid ? "🎬" : "🎵"} ${esc(m.name)}</strong><span>${specs}</span></div>
      <div class="pdf-card-controls">
        <select data-media-lang="${idx}" title="语音识别语言">
          <option value="auto" ${m.lang === "auto" ? "selected" : ""}>自动识别语种</option>
          <option value="zh" ${m.lang === "zh" ? "selected" : ""}>中文优先</option>
          <option value="en" ${m.lang === "en" ? "selected" : ""}>英文优先</option>
        </select>
        ${frameCtrl}
        <input type="text" data-media-range="${idx}" value="${esc(m.timeRange || "")}" placeholder="区间如 00:10-01:30" />
        <button type="button" class="btn btn-sm" data-media-apply="${idx}">重提取</button>
        <button type="button" class="btn btn-sm btn-danger" data-media-remove="${idx}">移除</button>
      </div>
    </div>
    <div class="media-preview-wrap">${player}</div>
    ${renderImagesStrip(m.keyframes, "media", idx, esc)}
    <details class="pdf-extract-box" ${m.hasSpeech ? "open" : ""}>
      <summary>语音转文字逐字稿 (${m.transcriptText.length} 字${m.transcriptTruncated ? " · 已截断" : ""}，支持直接微调修正)</summary>
      <textarea class="media-transcript-edit" rows="4" data-media-transcript="${idx}" placeholder="无语音或可在此手动补充说明...">${esc(m.transcriptText)}</textarea>
    </details>
  </div>`;
}

export function renderExtraAttachmentsHTML(docs, medias, esc) {
  const docHtml = (docs || []).map((d, i) => {
    if (d.kind === "word") return renderWordCard(d, i, esc);
    if (d.kind === "excel") return renderExcelCard(d, i, esc);
    if (d.kind === "ppt") return renderPptCard(d, i, esc);
    if (d.kind === "text") return renderTextCard(d, i, esc);
    if (d.kind === "archive") return renderZipCard(d, i, esc);
    return "";
  }).join("");
  const mediaHtml = (medias || []).map((m, i) => renderMediaCard(m, i, esc)).join("");
  return docHtml + mediaHtml;
}

export function appendExtraAttachmentsToAPI(m, textBlocks, parts) {
  for (const d of m.docs || []) {
    if (d.kind === "archive") continue;
    const labelMap = { word: "Word文档", excel: "Excel表格", ppt: "PPT演示文稿", text: "文本/代码文件" };
    const head = `[${labelMap[d.kind] || "文件"}: ${d.name}${d.selectedLabel ? ` | 范围:${d.selectedLabel}` : ""}]`;
    textBlocks.push(d.kind === "text" ? `${head}\n\`\`\`${d.format || ""}\n${d.text}\n\`\`\`` : `${head}\n${d.text}`);
  }
  for (const md of m.medias || []) {
    const info = md.metadata || {};
    const title = md.mediaType === "video" ? "视频文件" : "音频文件";
    const metaStr = [
      info.duration_label ? `时长:${info.duration_label}` : "",
      info.width ? `分辨率:${info.width}×${info.height}` : "",
      info.start_sec != null ? `已选区间:${md.timeRange}` : "",
    ].filter(Boolean).join(" | ");
    const lines = [`[${title}: ${md.name}${metaStr ? ` | ${metaStr}` : ""}]`];
    lines.push(md.transcriptText ? `--- 语音识别逐字稿（带时间戳）---\n${md.transcriptText}` : "[未检测到有效语音对白，请结合下方画面帧分析]");
    textBlocks.push(lines.join("\n"));
  }
  for (const d of m.docs || []) {
    for (const im of d.images || []) {
      if (!im?.url) continue;
      parts.push({ type: "text", text: `[${d.name}${im.pageNum ? ` 第${im.pageNum}页` : ""} 内嵌图像: ${im.name || "图片"}]` });
      parts.push({ type: "image_url", image_url: { url: im.url } });
    }
  }
  for (const md of m.medias || []) {
    for (const kf of md.keyframes || []) {
      if (!kf?.url) continue;
      parts.push({ type: "text", text: `[视频关键帧: ${md.name} @ ${kf.time_label || `${kf.timestamp}s`}]` });
      parts.push({ type: "image_url", image_url: { url: kf.url } });
    }
  }
}

export function renderMessageExtraHTML(m, esc) {
  const docBoxes = (m.docs || []).map(d => `<details class="pdf-extract-box"><summary>${KIND_ICON[d.kind] || "📄"} ${esc(d.name)}（${d.textChars} 字${d.images?.length ? ` · ${d.images.length} 张附图` : ""}）</summary><div class="pdf-extract-text">${esc(d.text)}</div></details>`).join("");
  const mediaBoxes = (m.medias || []).map(md => {
    const ic = md.mediaType === "video" ? "🎬" : "🎵";
    const dur = md.metadata?.duration_label ? ` · ${md.metadata.duration_label}` : "";
    return `<details class="pdf-extract-box"><summary>${ic} ${esc(md.name)}${dur}（逐字稿 ${md.transcriptText?.length || 0} 字${md.keyframes?.length ? ` · ${md.keyframes.length} 帧` : ""}）</summary><div class="pdf-extract-text">${esc(md.transcriptText || "无语音对白")}</div></details>`;
  }).join("");
  const extraImgs = [
    ...(m.docs || []).flatMap(d => (d.images || []).map(im => `<img src="${im.url}" class="chat-zoom" data-title="${esc(`${d.name} · ${im.name || "插图"}`)}" />`)),
    ...(m.medias || []).flatMap(md => (md.keyframes || []).map(kf => `<img src="${kf.url}" class="chat-zoom" data-title="${esc(`${md.name} @ ${kf.time_label}`)}" title="${esc(`${md.name} @ ${kf.time_label}`)}" />`)),
  ].join("");
  return { extraBoxes: docBoxes + mediaBoxes, extraImgs };
}

export function bindExtraCardEvents(box, ctx) {
  const { docs, medias, openLightbox, onRefresh, onReparseDoc, onReparseMedia, onImportZip, onRemoveMedia } = ctx;
  box.querySelectorAll("[data-doc-remove]").forEach(b => b.addEventListener("click", () => {
    docs.splice(Number(b.dataset.docRemove), 1);
    onRefresh();
  }));
  box.querySelectorAll("[data-media-remove]").forEach(b => b.addEventListener("click", () => {
    onRemoveMedia(Number(b.dataset.mediaRemove));
  }));
  box.querySelectorAll("[data-att-zoom]").forEach(img => img.addEventListener("click", () => {
    const [prefix, idxStr, iiStr] = img.dataset.attZoom.split(":");
    const item = prefix === "media" ? medias[Number(idxStr)] : docs[Number(idxStr)];
    const arr = prefix === "media" ? item?.keyframes : item?.images;
    const im = arr?.[Number(iiStr)];
    if (im?.url) openLightbox(`<img src="${im.url}" />`, { title: `${item.name} · ${im.time_label || im.name || ""}` });
  }));
  box.querySelectorAll("[data-att-delimg]").forEach(btn => btn.addEventListener("click", () => {
    const [prefix, idxStr, iiStr] = btn.dataset.attDelimg.split(":");
    const item = prefix === "media" ? medias[Number(idxStr)] : docs[Number(idxStr)];
    const arr = prefix === "media" ? item?.keyframes : item?.images;
    if (!arr) return;
    arr.splice(Number(iiStr), 1);
    const txtLen = prefix === "media" ? (item.transcriptText?.length || 0) : (item.text?.length || 0);
    item.estTokens = Math.ceil(txtLen * 0.75) + arr.reduce((s, im) => s + (im?.width && im?.height ? Math.max(300, Math.ceil((im.width * im.height) / 1000)) : 1200), 0);
    onRefresh();
  }));
  box.querySelectorAll("[data-doc-mode]").forEach(sel => sel.addEventListener("change", () => {
    onReparseDoc(Number(sel.dataset.docMode), { mode: sel.value });
  }));
  box.querySelectorAll("[data-sheet-check]").forEach(chk => chk.addEventListener("change", () => {
    const i = Number(chk.dataset.sheetCheck);
    const picked = Array.from(box.querySelectorAll(`[data-sheet-check="${i}"]:checked`)).map(el => el.value);
    const range = box.querySelector(`[data-sheet-range="${i}"]`)?.value || "";
    onReparseDoc(i, { selectedSheets: picked, rowRange: range });
  }));
  box.querySelectorAll("[data-sheet-apply]").forEach(b => b.addEventListener("click", () => {
    const i = Number(b.dataset.sheetApply);
    const picked = Array.from(box.querySelectorAll(`[data-sheet-check="${i}"]:checked`)).map(el => el.value);
    const range = box.querySelector(`[data-sheet-range="${i}"]`)?.value || "";
    onReparseDoc(i, { selectedSheets: picked, rowRange: range });
  }));
  box.querySelectorAll("[data-ppt-mode]").forEach(sel => sel.addEventListener("change", () => {
    const i = Number(sel.dataset.pptMode);
    onReparseDoc(i, { mode: sel.value, pageRange: box.querySelector(`[data-ppt-range="${i}"]`)?.value || "" });
  }));
  box.querySelectorAll("[data-ppt-apply]").forEach(b => b.addEventListener("click", () => {
    const i = Number(b.dataset.pptApply);
    onReparseDoc(i, { mode: box.querySelector(`[data-ppt-mode="${i}"]`)?.value || "both", pageRange: box.querySelector(`[data-ppt-range="${i}"]`)?.value || "" });
  }));
  box.querySelectorAll("[data-txt-apply]").forEach(b => b.addEventListener("click", () => {
    const i = Number(b.dataset.txtApply);
    onReparseDoc(i, { lineRange: box.querySelector(`[data-txt-range="${i}"]`)?.value || "", tailMode: false });
  }));
  box.querySelectorAll("[data-txt-tail]").forEach(b => b.addEventListener("click", () => {
    onReparseDoc(Number(b.dataset.txtTail), { lineRange: "", tailMode: true });
  }));
  box.querySelectorAll("[data-zip-check]").forEach(chk => chk.addEventListener("change", () => {
    const [i, ei] = chk.dataset.zipCheck.split(":").map(Number);
    if (docs[i]?.entries?.[ei]) docs[i].entries[ei].selected = chk.checked;
    const btn = box.querySelector(`[data-zip-import="${i}"]`);
    if (btn) btn.textContent = `导入所选 (${docs[i].entries.filter(e => e.selected).length})`;
  }));
  box.querySelectorAll("[data-zip-import]").forEach(b => b.addEventListener("click", () => {
    onImportZip(Number(b.dataset.zipImport));
  }));
  box.querySelectorAll("[data-media-apply]").forEach(b => b.addEventListener("click", () => {
    const i = Number(b.dataset.mediaApply);
    onReparseMedia(i, {
      lang: box.querySelector(`[data-media-lang="${i}"]`)?.value || "auto",
      maxFrames: Number(box.querySelector(`[data-media-frames="${i}"]`)?.value || 8),
      frameMode: box.querySelector(`[data-media-fmode="${i}"]`)?.value || "uniform",
      timeRange: box.querySelector(`[data-media-range="${i}"]`)?.value || "",
    });
  }));
  box.querySelectorAll("[data-media-transcript]").forEach(ta => ta.addEventListener("input", () => {
    const m = medias[Number(ta.dataset.mediaTranscript)];
    if (!m) return;
    m.transcriptText = ta.value;
    m.hasSpeech = Boolean(ta.value.trim());
    m.estTokens = Math.ceil(ta.value.length * 0.75) + (m.keyframes?.length || 0) * 1100;
  }));
  for (const [inpSel, btnSel] of [
    ["[data-sheet-range]", "data-sheet-apply"],
    ["[data-ppt-range]", "data-ppt-apply"],
    ["[data-txt-range]", "data-txt-apply"],
    ["[data-media-range]", "data-media-apply"],
  ]) {
    const attrName = inpSel.slice(1, -1);
    box.querySelectorAll(inpSel).forEach(inp => inp.addEventListener("keydown", (e) => {
      if (e.key !== "Enter") return;
      e.preventDefault();
      box.querySelector(`[${btnSel}="${inp.getAttribute(attrName)}"]`)?.click();
    }));
  }
}
