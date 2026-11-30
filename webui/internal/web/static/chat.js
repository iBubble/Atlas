(() => {
  const { $, esc, renderMarkdown, toast, apiFetch, openLightbox, state } = window.SRVOR;
  const PRESETS = {
    general: { name: "通用助手", prompt: "你是专业严谨的中文 AI 助手，请清晰、准确、结构化地回答问题。" },
    cad: { name: "CAD 工程审图专家", prompt: "你是资深机械/建筑 CAD 工程审图专家。请仔细识读上传的图纸或截图，重点核查尺寸标注、公差配合、视图投影关系、图例符号、材料及工艺要求，并指出潜在设计隐患与改进建议。" },
    pdf: { name: "PDF 文档与图表解析", prompt: "你是专业的文档与视觉分析专家。请结合提取的 PDF 文本层内容与页面渲染图像，准确解读文档正文、数据表格、统计图表、公式及扫描件内容，并在回答中标注具体页码依据。" },
    code: { name: "代码与架构助手", prompt: "你是资深全栈与系统架构师，擅长 Go/Python/分布式与容器架构，注重 SOLID 原则、性能瓶颈排查与安全边界。" },
  };
  let messages = [];
  let pendingImages = [];
  let pendingPdfs = [];
  let pdfReaderPromise = null;
  let abortCtrl = null;
  let metricsTimer = null;
  let nextMsgId = 1;

  function loadPdfReader() {
    if (!pdfReaderPromise) pdfReaderPromise = import("/pdf-reader.js");
    return pdfReaderPromise;
  }

  function countChars(str) { return str ? Array.from(str).length : 0; }
  function formatTTFT(ms) {
    const v = Math.max(0, ms || 0);
    return v < 1000 ? `${Math.round(v)}ms` : `${(v / 1000).toFixed(2)}s`;
  }
  function formatSec(ms) { return `${(Math.max(0, ms || 0) / 1000).toFixed(2)}s`; }

  const SMART_MAX_SIDE = 1920;
  const SMART_KEEP_BYTES = 350 * 1024;
  const SMART_JPEG_QUALITY = 0.85;

  function fmtSize(bytes) {
    const n = Math.max(0, Number(bytes) || 0);
    if (n < 1024) return `${n}B`;
    if (n < 1024 * 1024) return `${Math.round(n / 1024)}KB`;
    return `${(n / (1024 * 1024)).toFixed(1)}MB`;
  }

  function readBlobAsDataURL(blob) {
    return new Promise((res, rej) => {
      const rd = new FileReader();
      rd.onload = () => res(rd.result);
      rd.onerror = rej;
      rd.readAsDataURL(blob);
    });
  }

  function loadImageFromFile(file) {
    return new Promise((res, rej) => {
      const objUrl = URL.createObjectURL(file);
      const img = new Image();
      img.onload = () => { URL.revokeObjectURL(objUrl); res(img); };
      img.onerror = (err) => { URL.revokeObjectURL(objUrl); rej(err); };
      img.src = objUrl;
    });
  }

  async function processImageFile(file, lossless) {
    const origSize = file.size || 0;
    if (lossless) {
      const url = await readBlobAsDataURL(file);
      return { name: file.name, url, origSize, finalSize: origSize, compressed: false, mode: "raw" };
    }
    try {
      const img = await loadImageFromFile(file);
      const w = img.naturalWidth || img.width || 0;
      const h = img.naturalHeight || img.height || 0;
      const maxSide = Math.max(w, h);
      if (!maxSide || (origSize < SMART_KEEP_BYTES && maxSide <= SMART_MAX_SIDE)) {
        const url = await readBlobAsDataURL(file);
        return { name: file.name, url, origSize, finalSize: origSize, compressed: false, mode: "keep", width: w, height: h };
      }
      const scale = maxSide > SMART_MAX_SIDE ? SMART_MAX_SIDE / maxSide : 1;
      const tw = Math.max(1, Math.round(w * scale));
      const th = Math.max(1, Math.round(h * scale));
      const canvas = document.createElement("canvas");
      canvas.width = tw;
      canvas.height = th;
      const ctx = canvas.getContext("2d");
      if (!ctx) throw new Error("canvas 2d unavailable");
      ctx.fillStyle = "#ffffff";
      ctx.fillRect(0, 0, tw, th);
      ctx.imageSmoothingEnabled = true;
      ctx.imageSmoothingQuality = "high";
      ctx.drawImage(img, 0, 0, tw, th);
      const blob = await new Promise(res => canvas.toBlob(res, "image/jpeg", SMART_JPEG_QUALITY));
      if (!blob || blob.size >= origSize) {
        const url = await readBlobAsDataURL(file);
        return { name: file.name, url, origSize, finalSize: origSize, compressed: false, mode: "fallback", width: w, height: h };
      }
      const url = await readBlobAsDataURL(blob);
      return { name: file.name, url, origSize, finalSize: blob.size, compressed: true, mode: "opt", width: tw, height: th };
    } catch (_) {
      const url = await readBlobAsDataURL(file);
      return { name: file.name, url, origSize, finalSize: origSize, compressed: false, mode: "fallback" };
    }
  }

  function renderMetricsInner(m) {
    const mt = m.metrics;
    if (!mt) return "";
    const now = m.streaming ? performance.now() : (mt.endTime ?? performance.now());
    const elapsedMs = Math.max(0, now - mt.startTime);

    if (mt.firstTokenTime === null) {
      if (mt.status === "waiting") {
        return `<span class="metric-status waiting"><span class="metric-dot"></span>首字响应中… <strong>${formatTTFT(elapsedMs)}</strong></span>`
          + `<span class="metric-item">总耗时 <strong>${formatSec(elapsedMs)}</strong></span>`;
      }
      const label = mt.status === "aborted" ? "已中止" : (mt.status === "truncated" ? "⚠ 已达最大 Token 上限截断" : "请求失败");
      return `<span class="metric-status ${esc(mt.status)}"><span class="metric-dot"></span>${label}</span>`
        + `<span class="metric-item">TTFT <strong>--</strong></span>`
        + `<span class="metric-item">正文 <strong>0</strong> 字</span>`
        + `<span class="metric-item">总耗时 <strong>${formatSec(elapsedMs)}</strong></span>`;
    }

    const ttftMs = Math.max(0, mt.firstTokenTime - mt.startTime);
    const decodeMs = Math.max(0, now - mt.firstTokenTime);
    const decodeSec = Math.max(decodeMs, 10) / 1000;
    const totalChars = mt.contentChars + mt.reasoningChars;
    const charsPerSec = totalChars / decodeSec;

    const parts = [];
    if (mt.status === "streaming") {
      parts.push(`<span class="metric-status streaming"><span class="metric-dot"></span>生成中</span>`);
    } else if (mt.status === "aborted") {
      parts.push(`<span class="metric-status aborted"><span class="metric-dot"></span>已中止</span>`);
    } else if (mt.status === "truncated") {
      parts.push(`<span class="metric-status truncated"><span class="metric-dot"></span>⚠ 已达最大 Token 上限截断</span>`);
    } else if (mt.status === "error") {
      parts.push(`<span class="metric-status error"><span class="metric-dot"></span>异常中断</span>`);
    } else {
      parts.push(`<span class="metric-status done"><span class="metric-dot"></span>完成</span>`);
    }

    parts.push(`<span class="metric-item">TTFT <strong>${formatTTFT(ttftMs)}</strong></span>`);

    const compTok = typeof mt.usage?.completion_tokens === "number" ? mt.usage.completion_tokens : null;
    const promptTok = typeof mt.usage?.prompt_tokens === "number" ? mt.usage.prompt_tokens : null;
    if (compTok !== null && compTok > 0) {
      const tokPerSec = compTok / decodeSec;
      parts.push(`<span class="metric-item">速度 <strong>${tokPerSec.toFixed(1)} tok/s</strong> <span class="metric-sub">(${charsPerSec.toFixed(1)} 字/s)</span></span>`);
    } else {
      const estTok = mt.chunkCount > 0 ? mt.chunkCount / decodeSec : 0;
      const estHtml = m.streaming && estTok > 0 ? ` <span class="metric-sub">(~${estTok.toFixed(1)} tok/s)</span>` : "";
      parts.push(`<span class="metric-item">速度 <strong>${charsPerSec.toFixed(1)} 字/s</strong>${estHtml}</span>`);
    }

    const charsHtml = mt.reasoningChars > 0
      ? `正文 <strong>${mt.contentChars}</strong> 字 · 思考 <strong>${mt.reasoningChars}</strong> 字`
      : `正文 <strong>${mt.contentChars}</strong> 字`;
    parts.push(`<span class="metric-item">${charsHtml}</span>`);

    if (compTok !== null || promptTok !== null) {
      parts.push(`<span class="metric-item">Token: 输入 <strong>${promptTok ?? "-"}</strong> / 输出 <strong>${compTok ?? "-"}</strong></span>`);
    }
    parts.push(`<span class="metric-item">总耗时 <strong>${formatSec(elapsedMs)}</strong></span>`);
    if (mt.status === "truncated") {
      parts.push(`<span class="metric-item" style="color:var(--warn)">可调大顶部「最大 Token」以获取完整思考与回答</span>`);
    }
    return parts.join("");
  }

  function updateMetricsDOM(m) {
    const el = document.querySelector(`.msg-metrics[data-metrics-id="${m.id}"]`);
    if (el) el.innerHTML = renderMetricsInner(m);
  }

  function renderPane() {
    const pane = $("#tab-chat");
    if (!pane) return;
    pane.innerHTML = `
      <div class="chat-layout">
        <div class="chat-toolbar">
          <div style="min-width:155px"><label>预设角色</label><select id="chat-preset">${Object.entries(PRESETS).map(([k, v]) => `<option value="${k}">${v.name}</option>`).join("")}</select></div>
          <div style="width:92px"><label>温度 Temp</label><input id="chat-temp" type="number" step="0.1" min="0" max="2" value="0.6" /></div>
          <div style="width:168px" title="含思考链，输入+输出合计不超过 32768；默认 16384，填 0 或留空自动用满剩余上下文"><label>最大 Token（≤ 32768）</label><input id="chat-max-tokens" type="number" step="256" min="0" max="32768" value="16384" placeholder="自动" title="含思考链，输入+输出合计不超过 32768；填 0 或留空自动用满剩余上下文" /></div>
          <label class="row" style="margin:14px 4px 0;cursor:pointer;color:var(--text)"><input id="chat-thinking" type="checkbox" checked style="width:auto" />开启思考模式</label>
          <div class="row" style="margin-left:auto;margin-top:14px">
            <button id="chat-clear-btn" class="btn btn-sm">清空对话</button>
          </div>
        </div>
        <div id="chat-messages" class="chat-messages">
          <div class="card" style="color:var(--text-muted)">已接入 <strong>Qwen3.8-27B (:29101)</strong>：支持多轮流式对话、可折叠深度思考链、多张 CAD 图纸/截图上传（单图上限 20MB），以及 <strong>PDF 图文双通道读取</strong>（文本层提取 + 高清页面视觉融合分析，单份 PDF 上限 50MB）。</div>
        </div>
        <div class="composer">
          <div id="chat-thumbs" class="thumb-list"></div>
          <div id="chat-pdfs" class="pdf-list"></div>
          <textarea id="chat-input" rows="3" placeholder="输入问题，或上传/拖拽/粘贴图片与 PDF 文档（Ctrl+Enter / Cmd+Enter 发送）..."></textarea>
          <div class="row" style="justify-content:space-between">
            <div class="row" style="gap:8px;flex-wrap:wrap;align-items:center">
              <label class="btn btn-sm" style="margin:0;cursor:pointer">上传图片 / PDF<input id="chat-files" type="file" accept="image/png,image/jpeg,image/webp,application/pdf,.pdf" multiple hidden /></label>
              <label class="row" style="margin:0;cursor:pointer;font-size:12px;color:var(--text-muted);gap:4px" title="勾选后图片保留原分辨率直传，PDF 页面启用 2200px 超清渲染，适用于高精度 CAD 工程审图与密集表格"><input id="chat-raw-image" type="checkbox" style="width:auto;margin:0" />原图无损（CAD/PDF）</label>
              <span id="chat-img-hint" style="font-size:12px;color:var(--text-muted)"></span>
            </div>
            <div class="row">
              <button id="chat-stop-btn" class="btn btn-danger btn-sm hidden">停止生成</button>
              <button id="chat-send-btn" class="btn btn-primary btn-sm">发送消息</button>
            </div>
          </div>
        </div>
      </div>`;
    bindEvents();
  }

  function isPdfFile(file) {
    return Boolean(file && (file.type === "application/pdf" || /\.pdf$/i.test(file.name || "")));
  }

  function isImageFile(file) {
    return Boolean(file && (String(file.type || "").startsWith("image/") || /\.(png|jpe?g|webp)$/i.test(file.name || "")));
  }

  function bindEvents() {
    $("#chat-files").addEventListener("change", handleFiles);
    $("#chat-send-btn").addEventListener("click", sendChat);
    $("#chat-stop-btn").addEventListener("click", () => { if (abortCtrl) abortCtrl.abort(); });
    $("#chat-clear-btn").addEventListener("click", () => { if (abortCtrl) abortCtrl.abort(); messages = []; renderMessages(); toast("对话已清空"); });
    $("#chat-input").addEventListener("keydown", e => { if ((e.ctrlKey || e.metaKey) && e.key === "Enter") sendChat(); });
    $("#chat-input").addEventListener("paste", e => {
      const files = Array.from(e.clipboardData?.items || []).filter(it => it.kind === "file").map(it => it.getAsFile()).filter(Boolean);
      if (files.length) addFiles(files);
    });
    const composer = $(".composer");
    if (composer) {
      composer.addEventListener("dragover", e => { e.preventDefault(); composer.classList.add("is-dragover"); });
      composer.addEventListener("dragleave", e => { if (!composer.contains(e.relatedTarget)) composer.classList.remove("is-dragover"); });
      composer.addEventListener("drop", e => {
        e.preventDefault();
        composer.classList.remove("is-dragover");
        if (e.dataTransfer?.files?.length) addFiles(e.dataTransfer.files);
      });
    }
    $("#chat-max-tokens").addEventListener("change", (e) => {
      const v = Number(e.target.value);
      if (Number.isFinite(v) && v > 32768) {
        e.target.value = "32768";
        toast("最大 Token 上限为 32768（含思考链，输入+输出合计），已自动调整为 32768", "err");
      }
    });
  }

  async function addFiles(fileList) {
    const files = Array.from(fileList || []);
    if (!files.length) return;
    const lossless = Boolean($("#chat-raw-image")?.checked);
    const hintEl = $("#chat-img-hint");
    for (const file of files) {
      if (isPdfFile(file)) {
        try {
          if (hintEl) hintEl.textContent = `正在加载 PDF 解析引擎 (${file.name})...`;
          const { extractPdfFile } = await loadPdfReader();
          const item = await extractPdfFile(file, {
            mode: "both",
            pageRange: "",
            lossless,
            onProgress: (cur, tot, pageNum) => {
              if (hintEl) hintEl.textContent = `正在解析 ${file.name} (${cur}/${tot}，第 ${pageNum} 页)...`;
            },
          });
          pendingPdfs.push(item);
        } catch (err) {
          toast(err?.message || `解析 ${file.name} 失败`, "err");
        }
      } else if (isImageFile(file)) {
        if (file.size > 20 * 1024 * 1024) { toast(`${file.name} 超过 20MB 上限`, "err"); continue; }
        if (hintEl) hintEl.textContent = lossless ? "正在读取原图..." : "正在智能高清优化图片...";
        const item = await processImageFile(file, lossless);
        pendingImages.push(item);
      } else {
        toast(`不支持的文件格式：${file.name}（仅支持 PNG/JPG/WebP/PDF）`, "err");
      }
    }
    renderThumbs();
    renderPdfs();
  }

  async function handleFiles(e) {
    await addFiles(e.target.files);
    e.target.value = "";
  }

  function updateAttachmentHint() {
    const hintEl = $("#chat-img-hint");
    if (!hintEl) return;
    if (!pendingImages.length && !pendingPdfs.length) { hintEl.textContent = ""; return; }
    const parts = [];
    if (pendingImages.length) {
      const origSum = pendingImages.reduce((s, x) => s + (x.origSize || 0), 0);
      const finalSum = pendingImages.reduce((s, x) => s + (x.finalSize || 0), 0);
      const anyOpt = pendingImages.some(x => x.compressed);
      const allRaw = pendingImages.every(x => x.mode === "raw");
      const detail = anyOpt ? `优化 ${fmtSize(origSum)} → ${fmtSize(finalSum)}` : (allRaw ? `原图 ${fmtSize(finalSum)}` : fmtSize(finalSum));
      parts.push(`${pendingImages.length} 张图片 (${detail})`);
    }
    if (pendingPdfs.length) {
      const pageSum = pendingPdfs.reduce((s, p) => s + p.pages.length, 0);
      const tokSum = pendingPdfs.reduce((s, p) => s + (p.estTokens || 0), 0);
      parts.push(`${pendingPdfs.length} 份 PDF (共 ${pageSum} 页, 约 ${tokSum} tokens)`);
    }
    hintEl.textContent = `已附带 ${parts.join(" · ")}`;
  }

  function renderThumbs() {
    $("#chat-thumbs").innerHTML = pendingImages.map((img, i) => {
      const tip = img.compressed
        ? `${img.name} · 已优化 ${fmtSize(img.origSize)} → ${fmtSize(img.finalSize)}${img.width ? ` (${img.width}×${img.height})` : ""}`
        : `${img.name} · ${img.mode === "raw" ? "原图无损" : "保留原图"} ${fmtSize(img.finalSize)}`;
      const badge = img.compressed ? fmtSize(img.finalSize) : (img.mode === "raw" ? "原图" : fmtSize(img.finalSize));
      return `<div class="thumb-chip"><img src="${img.url}" title="${esc(tip)}" /><span style="position:absolute;left:2px;right:2px;bottom:2px;background:rgba(0,0,0,0.68);color:#fff;font-size:10px;line-height:1.25;padding:1px 3px;border-radius:4px;text-align:center;pointer-events:none;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${esc(badge)}</span><button data-idx="${i}">×</button></div>`;
    }).join("");
    $("#chat-thumbs").querySelectorAll("button").forEach(b => b.addEventListener("click", () => {
      pendingImages.splice(Number(b.dataset.idx), 1); renderThumbs();
    }));
    updateAttachmentHint();
  }

  async function reparsePdf(idx, mode, pageRange) {
    const cur = pendingPdfs[idx];
    if (!cur?.file) return;
    const hintEl = $("#chat-img-hint");
    try {
      const { extractPdfFile } = await loadPdfReader();
      pendingPdfs[idx] = await extractPdfFile(cur.file, {
        id: cur.id, mode, pageRange, lossless: Boolean($("#chat-raw-image")?.checked),
        onProgress: (c, t, p) => { if (hintEl) hintEl.textContent = `重解析 ${cur.name} (${c}/${t}，第 ${p} 页)...`; },
      });
    } catch (err) {
      toast(err?.message || "PDF 重解析失败", "err");
    }
    renderPdfs();
  }

  function renderPdfs() {
    const box = $("#chat-pdfs");
    if (!box) return;
    box.innerHTML = pendingPdfs.map((pdf, i) => {
      const thumbs = pdf.pages.filter(pg => pg.url).map((pg) => {
        const pi = pdf.pages.indexOf(pg);
        return `<div class="pdf-page-chip"><img src="${pg.url}" data-pdf-zoom="${i}:${pi}" title="第 ${pg.pageNum} 页 (${pg.width}×${pg.height})" /><span>P${pg.pageNum}</span><button type="button" data-pdf-delpage="${i}:${pi}" title="移除第 ${pg.pageNum} 页">×</button></div>`;
      }).join("");
      const truncHint = (pdf.pagesTruncated ? " · 页数已截断" : "") + (pdf.textTruncated ? " · 文本已截断" : "");
      return `<div class="pdf-card">
        <div class="pdf-card-head">
          <div class="pdf-card-meta"><strong>📄 ${esc(pdf.name)}</strong><span>${fmtSize(pdf.origSize)} · 共 ${pdf.totalPages} 页 · 已选 ${esc(pdf.selectedLabel || "-")} (${pdf.pages.length}页) · ${pdf.totalTextChars} 字${truncHint}</span></div>
          <div class="pdf-card-controls">
            <select data-pdf-mode="${i}">
              <option value="both" ${pdf.mode === "both" ? "selected" : ""}>图文混合</option>
              <option value="text" ${pdf.mode === "text" ? "selected" : ""}>仅文字</option>
              <option value="image" ${pdf.mode === "image" ? "selected" : ""}>仅图像</option>
            </select>
            <input type="text" data-pdf-range="${i}" value="${esc(pdf.pageRange || "")}" placeholder="页码如 1-5,8" />
            <button type="button" class="btn btn-sm" data-pdf-apply="${i}">应用</button>
            <button type="button" class="btn btn-sm btn-danger" data-pdf-remove="${i}">移除</button>
          </div>
        </div>
        ${thumbs ? `<div class="pdf-page-thumbs">${thumbs}</div>` : ""}
      </div>`;
    }).join("");
    box.querySelectorAll("[data-pdf-remove]").forEach(b => b.addEventListener("click", () => {
      pendingPdfs.splice(Number(b.dataset.pdfRemove), 1); renderPdfs();
    }));
    box.querySelectorAll("[data-pdf-delpage]").forEach(b => b.addEventListener("click", () => {
      const [i, pi] = b.dataset.pdfDelpage.split(":").map(Number);
      const pdf = pendingPdfs[i];
      if (!pdf) return;
      pdf.pages.splice(pi, 1);
      if (!pdf.pages.length) { pendingPdfs.splice(i, 1); renderPdfs(); return; }
      pdf.selectedPages = pdf.pages.map(p => p.pageNum);
      pdf.selectedLabel = pdf.selectedPages.join(",");
      pdf.totalTextChars = pdf.pages.reduce((s, p) => s + (p.text?.length || 0), 0);
      pdf.totalImageBytes = pdf.pages.reduce((s, p) => s + (p.imageBytes || 0), 0);
      pdf.estTokens = pdf.pages.reduce((s, p) => s + (p.width && p.height ? Math.ceil((p.width * p.height) / 1000) : 0), 0) + Math.ceil(pdf.totalTextChars * 0.75);
      renderPdfs();
    }));
    box.querySelectorAll("[data-pdf-zoom]").forEach(img => img.addEventListener("click", () => {
      const [i, pi] = img.dataset.pdfZoom.split(":").map(Number);
      const pdf = pendingPdfs[i], pg = pdf?.pages[pi];
      if (pg?.url) openLightbox(`<img src="${pg.url}" />`, { title: `${pdf.name} · 第 ${pg.pageNum} 页`, filename: `${pdf.name.replace(/\.pdf$/i, "")}_p${pg.pageNum}.jpg` });
    }));
    box.querySelectorAll("[data-pdf-apply]").forEach(b => b.addEventListener("click", () => {
      const i = Number(b.dataset.pdfApply);
      reparsePdf(i, box.querySelector(`[data-pdf-mode="${i}"]`)?.value || "both", box.querySelector(`[data-pdf-range="${i}"]`)?.value || "");
    }));
    box.querySelectorAll("[data-pdf-mode]").forEach(sel => sel.addEventListener("change", () => {
      const i = Number(sel.dataset.pdfMode);
      reparsePdf(i, sel.value, box.querySelector(`[data-pdf-range="${i}"]`)?.value || "");
    }));
    box.querySelectorAll("[data-pdf-range]").forEach(inp => inp.addEventListener("keydown", e => {
      if (e.key !== "Enter") return;
      e.preventDefault();
      const i = Number(inp.dataset.pdfRange);
      reparsePdf(i, box.querySelector(`[data-pdf-mode="${i}"]`)?.value || "both", inp.value);
    }));
    updateAttachmentHint();
  }

  function renderMessages() {
    const box = $("#chat-messages");
    if (!messages.length) { box.innerHTML = `<div class="card" style="color:var(--text-muted)">对话为空，请输入问题或上传图纸/PDF 开始实验。</div>`; return; }
    box.innerHTML = messages.map(m => {
      const pdfHtml = (m.pdfs || []).map(p => {
        const txt = p.pages.map(pg => pg.text ? `[第 ${pg.pageNum} 页]\n${pg.text}` : `[第 ${pg.pageNum} 页: 扫描/图像页]`).join("\n\n");
        const modeTxt = p.mode === "text" ? "仅文字" : (p.mode === "image" ? "仅图像" : "图文混合");
        return `<details class="pdf-extract-box"><summary>📄 ${esc(p.name)}（${modeTxt} · 共 ${p.totalPages} 页 · 已选 ${esc(p.selectedLabel || p.pages.length)} · ${p.totalTextChars} 字）</summary><div class="pdf-extract-text">${esc(txt || "仅图像模式，未提取文本")}</div></details>`;
      }).join("");
      const pdfImgs = (m.pdfs || []).flatMap(p => p.pages.filter(pg => pg.url).map(pg => `<img src="${pg.url}" class="chat-zoom" data-title="${esc(`${p.name} · 第 ${pg.pageNum} 页`)}" title="${esc(`${p.name} · 第 ${pg.pageNum} 页`)}" />`)).join("");
      const imgs = (m.images || []).map(u => `<img src="${u}" class="chat-zoom" />`).join("") + pdfImgs;
      const thinkLen = m.metrics ? m.metrics.reasoningChars : countChars(m.reasoning);
      const think = m.reasoning ? `<details class="think-box" ${m.streaming ? "open" : ""}><summary>深度思考过程 (${thinkLen} 字)</summary><div class="think-content">${esc(m.reasoning)}</div></details>` : "";
      const body = m.role === "assistant" ? renderMarkdown(m.content || (m.streaming ? "思考中..." : "")) : esc(m.content).replace(/\n/g, "<br>");
      const metricsBar = m.role === "assistant" && m.metrics ? `<div class="msg-metrics" data-metrics-id="${m.id}">${renderMetricsInner(m)}</div>` : "";
      return `<div class="msg ${m.role}"><div class="msg-role"><span>${m.role === "user" ? "用户" : "Qwen3.8-27B"}</span></div>${pdfHtml ? `<div class="msg-pdfs">${pdfHtml}</div>` : ""}${imgs ? `<div class="msg-images">${imgs}</div>` : ""}${think}<div class="msg-body">${body}</div>${metricsBar}</div>`;
    }).join("");
    box.querySelectorAll(".chat-zoom").forEach(img => img.addEventListener("click", () => openLightbox(`<img src="${img.src}" />`, img.dataset.title ? { title: img.dataset.title } : {})));
    box.scrollTop = box.scrollHeight;
  }

  function isFailedAssistantMessage(m) {
    if (!m || m.role !== "assistant") return false;
    if (m.metrics?.status !== "error") return false;
    const clean = String(m.content || "").replace(/\n*\[请求失败\][\s\S]*$/m, "").trim();
    return (m.metrics?.contentChars ?? 0) === 0 || !clean;
  }

  function estimateConversationTokens() {
    let total = 200;
    for (let i = 0; i < messages.length; i++) {
      const m = messages[i];
      if (isFailedAssistantMessage(m)) continue;
      if (i + 1 < messages.length && isFailedAssistantMessage(messages[i + 1])) continue;
      total += Math.ceil(String(m.content || "").length * 0.75);
      total += (m.images?.length || 0) * 1600;
      for (const p of m.pdfs || []) total += (p.estTokens || 0);
    }
    return total;
  }

  function buildAPIMessages() {
    const sys = PRESETS[$("#chat-preset").value]?.prompt || PRESETS.general.prompt;
    const out = [{ role: "system", content: sys }];
    const skip = new Set();
    for (let i = 0; i < messages.length; i++) {
      if (isFailedAssistantMessage(messages[i])) {
        skip.add(i);
        if (i > 0 && messages[i - 1].role === "user") skip.add(i - 1);
      }
    }
    for (let i = 0; i < messages.length; i++) {
      if (skip.has(i)) continue;
      const m = messages[i];
      if (m.role === "user" && (m.images?.length || m.pdfs?.length)) {
        const textBlocks = [];
        if (m.content) textBlocks.push(m.content);
        for (const pdf of m.pdfs || []) {
          const modeLabel = pdf.mode === "text" ? "仅文字" : (pdf.mode === "image" ? "仅图像" : "图文混合");
          const lines = [`[PDF文档: ${pdf.name} | 共${pdf.totalPages}页 | 模式:${modeLabel} | 已选页:${pdf.selectedLabel || "-"}]`];
          for (const pg of pdf.pages || []) {
            if (pg.text) lines.push(`--- 第 ${pg.pageNum} 页文本 ---\n${pg.text}`);
            else if (pg.isScanned && pg.url) lines.push(`--- 第 ${pg.pageNum} 页 ---\n[无内嵌文本层，属扫描件或纯图形页，请直接识读下方第 ${pg.pageNum} 页图像]`);
          }
          textBlocks.push(lines.join("\n"));
        }
        if (!textBlocks.length) textBlocks.push("请分析这些图片与文档内容");
        const parts = [{ type: "text", text: textBlocks.join("\n\n") }];
        (m.images || []).forEach(url => parts.push({ type: "image_url", image_url: { url } }));
        for (const pdf of m.pdfs || []) {
          for (const pg of pdf.pages || []) {
            if (!pg.url) continue;
            parts.push({ type: "text", text: `[PDF页面图像: ${pdf.name} 第 ${pg.pageNum}/${pdf.totalPages} 页]` });
            parts.push({ type: "image_url", image_url: { url: pg.url } });
          }
        }
        out.push({ role: "user", content: parts });
      } else if (m.role === "assistant" && m.metrics?.status === "error") {
        const clean = String(m.content || "").replace(/\n*\[请求失败\][\s\S]*$/m, "").trim();
        if (clean) out.push({ role: m.role, content: clean });
      } else {
        out.push({ role: m.role, content: m.content });
      }
    }
    return out;
  }

  async function sendChat() {
    const text = $("#chat-input").value.trim();
    if (!text && !pendingImages.length && !pendingPdfs.length) return;
    if (abortCtrl) return;

    const pdfSnapshots = pendingPdfs.map(({ file, ...rest }) => ({ ...rest, pages: rest.pages.map(pg => ({ ...pg })) }));
    messages.push({ role: "user", content: text, images: pendingImages.map(i => i.url), pdfs: pdfSnapshots });
    pendingImages = [];
    pendingPdfs = [];
    $("#chat-input").value = "";
    renderThumbs();
    renderPdfs();

    const estPromptTokens = estimateConversationTokens();
    const apiMsgs = buildAPIMessages();
    const assistantMsg = {
      id: nextMsgId++,
      role: "assistant",
      content: "",
      reasoning: "",
      streaming: true,
      metrics: {
        startTime: performance.now(),
        firstTokenTime: null,
        endTime: null,
        contentChars: 0,
        reasoningChars: 0,
        chunkCount: 0,
        usage: null,
        finishReason: null,
        status: "waiting",
      },
    };
    messages.push(assistantMsg);
    renderMessages();

    abortCtrl = new AbortController();
    $("#chat-send-btn").disabled = true;
    $("#chat-stop-btn").classList.remove("hidden");
    const modelId = state.services.llm?.models?.[0] || "qwen3.8-27b";
    if (metricsTimer) clearInterval(metricsTimer);
    metricsTimer = setInterval(() => updateMetricsDOM(assistantMsg), 100);

    const handleSSELine = (raw) => {
      const line = raw.trim();
      if (!line.startsWith("data:")) return;
      const data = line.slice(5).trim();
      if (!data || data === "[DONE]") return;
      try {
        const parsed = JSON.parse(data);
        const choice = parsed.choices?.[0] || {};
        const delta = choice.delta || {};
        const r1 = typeof delta.reasoning === "string" ? delta.reasoning : "";
        const r2 = typeof delta.reasoning_content === "string" ? delta.reasoning_content : "";
        const c = typeof delta.content === "string" ? delta.content : "";
        let changed = false;
        if (r1 || r2 || c) {
          if (assistantMsg.metrics.firstTokenTime === null) {
            assistantMsg.metrics.firstTokenTime = performance.now();
            assistantMsg.metrics.status = "streaming";
          }
          assistantMsg.metrics.chunkCount += 1;
          if (r1) { assistantMsg.reasoning += r1; assistantMsg.metrics.reasoningChars += countChars(r1); }
          if (r2) { assistantMsg.reasoning += r2; assistantMsg.metrics.reasoningChars += countChars(r2); }
          if (c) { assistantMsg.content += c; assistantMsg.metrics.contentChars += countChars(c); }
          changed = true;
        }
        if (typeof choice.finish_reason === "string" && choice.finish_reason) {
          assistantMsg.metrics.finishReason = choice.finish_reason;
          if (choice.finish_reason === "length") {
            assistantMsg.metrics.status = "truncated";
            changed = true;
          }
        }
        if (parsed.usage && typeof parsed.usage === "object") {
          assistantMsg.metrics.usage = parsed.usage;
          if (!changed) updateMetricsDOM(assistantMsg);
        }
        if (changed) renderMessages();
      } catch (_) {}
    };

    try {
      const reqBody = {
        model: modelId, messages: apiMsgs, stream: true,
        stream_options: { include_usage: true },
        temperature: Number($("#chat-temp").value) || 0.6,
        chat_template_kwargs: { enable_thinking: $("#chat-thinking").checked },
      };
      const rawMaxTok = $("#chat-max-tokens").value.trim();
      const parsedMaxTok = rawMaxTok === "" ? 0 : Math.floor(Number(rawMaxTok));
      if (Number.isFinite(parsedMaxTok) && parsedMaxTok > 32768) {
        $("#chat-max-tokens").value = "32768";
        toast("最大 Token 上限为 32768（含思考链，输入+输出合计），已自动限制为 32768", "err");
        reqBody.max_tokens = 32768;
      } else if (Number.isFinite(parsedMaxTok) && parsedMaxTok > 0) {
        reqBody.max_tokens = parsedMaxTok;
      }
      if (reqBody.max_tokens && estPromptTokens + reqBody.max_tokens > 32000 && estPromptTokens < 30500) {
        delete reqBody.max_tokens;
        toast(`多模态输入预估约 ${estPromptTokens} tokens，已自动放开 max_tokens 以用满 32768 剩余上下文`);
      }
      const payloadStr = JSON.stringify(reqBody);
      if (payloadStr.length > 60 * 1024 * 1024) {
        throw new Error("本次请求体积超过 60MB 上限，请减少 PDF 页数或取消「原图无损」");
      }
      const resp = await apiFetch("/api/chat/completions", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        signal: abortCtrl.signal,
        body: payloadStr,
      });
      if (!resp.ok) { const e = await resp.json().catch(() => ({})); throw new Error(e.error || `HTTP ${resp.status}`); }

      const reader = resp.body.getReader();
      const decoder = new TextDecoder("utf-8");
      let buf = "";
      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += decoder.decode(value, { stream: true });
        const lines = buf.split("\n");
        buf = lines.pop() || "";
        for (const raw of lines) handleSSELine(raw);
      }
      if (buf.trim()) handleSSELine(buf);
    } catch (err) {
      if (err.name === "AbortError") {
        assistantMsg.metrics.status = "aborted";
        toast("已中断生成");
      } else {
        assistantMsg.metrics.status = "error";
        assistantMsg.content += `\n\n[请求失败] ${err.message}`;
        toast(err.message, "err");
      }
    } finally {
      if (metricsTimer) { clearInterval(metricsTimer); metricsTimer = null; }
      assistantMsg.metrics.endTime = performance.now();
      if (assistantMsg.metrics.finishReason === "length" && assistantMsg.metrics.status !== "aborted" && assistantMsg.metrics.status !== "error") {
        assistantMsg.metrics.status = "truncated";
      } else if (assistantMsg.metrics.status === "waiting" || assistantMsg.metrics.status === "streaming") {
        assistantMsg.metrics.status = "done";
      }
      assistantMsg.streaming = false;
      abortCtrl = null;
      $("#chat-send-btn").disabled = false;
      $("#chat-stop-btn").classList.add("hidden");
      renderMessages();
    }
  }

  document.addEventListener("DOMContentLoaded", renderPane);
})();
