(() => {
  const { $, esc, toast, formatDuration, formatBytes, apiFetch } = window.SRVOR;
  let srcFile = null;
  let srcPreviewUrl = "";
  let srcGalleryItem = null;
  let charItems = []; // { kind: 'file'|'gallery', file?, filename?, preview, label }
  let galleryVideos = [];
  let galleryImages = [];
  let pollTimer = null;
  let tickTimer = null;
  let lastTasks = [];
  let lastSyncAt = 0;
  const cardSigs = new Map();
  const etaCeilingByTask = new Map();
  const etaStatusByTask = new Map();

  function renderPane() {
    const pane = $("#tab-recast");
    if (!pane) return;
    pane.innerHTML = `
      <div class="grid-2">
        <form id="recast-form" class="card stack scroll-y">
          <h3 style="margin:0">自动白模角色替换 (H3 Ref2VA)</h3>
          <div style="font-size:12px;color:var(--text-muted)">上传或从画廊选择原始视频与目标角色图：系统自动用 CPU 生成 3D 哑光白模驱动动作，结合可选首帧定妆与 Qwen3.8 多模态指令，驱动 MiniMax-H3 Ref2VA 完成高一致角色替换。</div>

          <div class="recast-step-box">
            <div class="recast-step-head">
              <strong>1. 原始视频（驱动动作与镜头）</strong>
              <div class="api-seg" id="rc-src-tabs">
                <button type="button" class="api-seg-btn active" data-src="upload">本地上传</button>
                <button type="button" class="api-seg-btn" data-src="gallery">作品画廊</button>
              </div>
            </div>
            <div id="rc-src-upload-wrap">
              <input id="rc-src-file" type="file" accept="video/mp4,video/quicktime,.mp4,.mov" />
              <div class="prompt-expand-tip">支持 MP4 / MOV（自动规范化为 24fps、2~15 秒、短边 ≤768px）。</div>
            </div>
            <div id="rc-src-gallery-wrap" class="hidden stack">
              <div class="row">
                <select id="rc-src-gallery-sel"><option value="">正在加载画廊视频…</option></select>
                <button type="button" class="btn btn-sm" id="rc-refresh-gal-btn">刷新</button>
              </div>
            </div>
            <div id="rc-src-preview" class="hidden" style="margin-top:6px"></div>
          </div>

          <div class="recast-step-box">
            <div class="recast-step-head">
              <strong>2. 目标角色图片（1~4 张）</strong>
              <span class="upload-spec-hint" id="rc-char-count">0 / 4</span>
            </div>
            <input id="rc-char-file" type="file" accept="image/png,image/jpeg,image/webp" multiple />
            <div class="row" style="margin-top:4px">
              <select id="rc-char-gallery-sel" style="flex:1"><option value="">或从作品画廊追加角色图…</option></select>
              <button type="button" class="btn btn-sm" id="rc-add-char-gal-btn">添加</button>
            </div>
            <div id="rc-char-thumbs" class="thumb-list" style="margin-top:6px"></div>
          </div>

          <div class="field-grid">
            <div><label>白模生成方式</label>
              <select id="rc-clay-mode">
                <option value="subject_clay">主体 3D 白模 · 保留原背景（推荐）</option>
                <option value="full_clay">全画面 3D 白模 · 全局重绘</option>
                <option value="passthrough">跳过白模 · 原视频直换</option>
              </select>
            </div>
            <div><label>加速与采样</label>
              <select id="rc-turbo">
                <option value="ref2v_8step">Ref2V Turbo 8步（9步 · shift=6，推荐）</option>
                <option value="none">标准高质量（21步 · shift=12）</option>
              </select>
            </div>
          </div>

          <div class="field-grid">
            <div><label>输出时长（0=自动匹配原视频，限 4~15s）</label><input id="rc-duration" type="number" step="0.5" min="0" max="15" value="0" /></div>
            <div><label>随机种子 Seed（选填）</label><input id="rc-seed" type="number" placeholder="留空自动随机" /></div>
          </div>

          <div>
            <label>补充替换描述（选填，留空由 Qwen3.8 视觉自动生成多模态英文指令）</label>
            <textarea id="rc-prompt" rows="2" placeholder="例如：保持人物脸型与盔甲质感，夜间霓虹光影自然打在角色身上…"></textarea>
          </div>

          <div class="subtitle-opt-box">
            <label class="prompt-expand-toggle"><input id="rc-keyframe" type="checkbox" checked /><span>🎨 启用 Qwen-Image-Edit 首帧定妆（推荐单人角色图；多人/大景参考图可取消直换）</span></label>
            <label class="prompt-expand-toggle"><input id="rc-anti-liquify" type="checkbox" /><span>🛡️ 开启防液化高画质（大幅度打斗/快速转身推荐，耗时约 1.26×）</span></label>
            <label class="prompt-expand-toggle"><input id="rc-keep-audio" type="checkbox" /><span>🔊 保留原视频音轨进入驱动参考</span></label>
            <div class="subtitle-opt-head" style="margin-top:2px">
              <label class="prompt-expand-toggle"><input id="rc-sub-enabled" type="checkbox" /><span>🎬 同步生成硬字幕（CPU）</span></label>
              <div id="rc-sub-langs" class="subtitle-lang-group is-disabled">
                <label class="subtitle-lang-chip"><input id="rc-sub-zh" type="checkbox" checked disabled /><span>中文</span></label>
                <label class="subtitle-lang-chip"><input id="rc-sub-en" type="checkbox" disabled /><span>英文</span></label>
              </div>
            </div>
          </div>

          <button type="submit" class="btn btn-primary btn-full" id="rc-submit-btn">开始白模角色替换</button>
        </form>

        <div class="card stack scroll-y">
          <div class="row" style="justify-content:space-between">
            <h3 style="margin:0">白模换角流水线 & 三联对比预览</h3>
            <div class="row" style="gap:6px">
              <button type="button" id="rc-clear-btn" class="btn btn-sm">清空已结束</button>
              <button type="button" id="rc-refresh-btn" class="btn btn-sm">刷新队列</button>
            </div>
          </div>
          <div id="rc-task-list" class="stack"></div>
        </div>
      </div>`;
    bindEvents();
  }

  function bindEvents() {
    $("#rc-src-tabs").querySelectorAll("button").forEach(btn => {
      btn.addEventListener("click", () => {
        $("#rc-src-tabs").querySelectorAll("button").forEach(b => b.classList.toggle("active", b === btn));
        const mode = btn.dataset.src;
        $("#rc-src-upload-wrap").classList.toggle("hidden", mode !== "upload");
        $("#rc-src-gallery-wrap").classList.toggle("hidden", mode !== "gallery");
        renderSrcPreview();
      });
    });
    $("#rc-src-file").addEventListener("change", e => {
      const f = (e.target.files || [])[0] || null;
      if (srcPreviewUrl) { URL.revokeObjectURL(srcPreviewUrl); srcPreviewUrl = ""; }
      srcFile = f;
      if (f) srcPreviewUrl = URL.createObjectURL(f);
      renderSrcPreview();
    });
    $("#rc-src-gallery-sel").addEventListener("change", e => {
      const fn = e.target.value;
      srcGalleryItem = galleryVideos.find(v => v.filename === fn) || null;
      renderSrcPreview();
    });
    $("#rc-refresh-gal-btn").addEventListener("click", loadGalleryAssets);
    $("#rc-char-file").addEventListener("change", onAddCharFiles);
    $("#rc-add-char-gal-btn").addEventListener("click", onAddCharFromGallery);
    $("#rc-sub-enabled").addEventListener("change", syncSubtitleUI);
    $("#recast-form").addEventListener("submit", submitRecastTask);
    $("#rc-refresh-btn").addEventListener("click", loadTasks);
    $("#rc-clear-btn").addEventListener("click", clearFinishedTasks);
    syncSubtitleUI();
    loadGalleryAssets();
  }

  function activeSrcMode() {
    return $("#rc-src-tabs .active")?.dataset?.src || "upload";
  }

  function renderSrcPreview() {
    const box = $("#rc-src-preview");
    const mode = activeSrcMode();
    if (mode === "upload" && srcFile && srcPreviewUrl) {
      box.classList.remove("hidden");
      box.innerHTML = `<video controls muted playsinline preload="metadata" src="${srcPreviewUrl}" class="recast-mini-video"></video>
        <div class="prompt-expand-tip">${esc(srcFile.name)} · ${formatBytes(srcFile.size)}</div>`;
      return;
    }
    if (mode === "gallery" && srcGalleryItem) {
      box.classList.remove("hidden");
      box.innerHTML = `<video controls muted playsinline preload="metadata" src="${esc(srcGalleryItem.url)}" class="recast-mini-video"></video>
        <div class="prompt-expand-tip">${esc(srcGalleryItem.filename)} · ${esc((srcGalleryItem.prompt || "").slice(0, 60))}</div>`;
      return;
    }
    box.classList.add("hidden");
    box.innerHTML = "";
  }

  async function loadGalleryAssets() {
    try {
      const resp = await apiFetch("/api/gallery");
      if (!resp.ok) return;
      const { items = [] } = await resp.json();
      galleryVideos = items.filter(it => it.media_type === "videos" && !it.filename.startsWith("h3clay_"));
      galleryImages = items.filter(it => it.media_type === "images");
      const vSel = $("#rc-src-gallery-sel");
      const prevV = vSel.value;
      vSel.innerHTML = `<option value="">-- 请选择作品画廊中的原始视频 (${galleryVideos.length}) --</option>` +
        galleryVideos.map(v => `<option value="${esc(v.filename)}">${esc(v.filename)} (${esc((v.prompt || "无描述").slice(0, 28))})</option>`).join("");
      if (prevV && galleryVideos.some(v => v.filename === prevV)) vSel.value = prevV;

      const iSel = $("#rc-char-gallery-sel");
      iSel.innerHTML = `<option value="">或从作品画廊追加角色图 (${galleryImages.length})…</option>` +
        galleryImages.map(im => `<option value="${esc(im.filename)}">${esc(im.filename)} (${esc((im.prompt || "无描述").slice(0, 24))})</option>`).join("");
    } catch (_) {}
  }

  function renderCharThumbs() {
    $("#rc-char-count").textContent = `${charItems.length} / 4`;
    $("#rc-char-thumbs").innerHTML = charItems.map((c, i) => `
      <div class="thumb-chip" title="#${i + 1} ${esc(c.label)}">
        <img src="${esc(c.preview)}" />
        <span class="recast-char-tag">${i === 0 ? "#1主角" : "#" + (i + 1)}</span>
        <button type="button" data-idx="${i}">×</button>
      </div>`).join("");
    $("#rc-char-thumbs").querySelectorAll("button").forEach(b => b.addEventListener("click", () => {
      const [rem] = charItems.splice(Number(b.dataset.idx), 1);
      if (rem && rem.kind === "file" && rem.preview) URL.revokeObjectURL(rem.preview);
      renderCharThumbs();
    }));
  }

  function onAddCharFiles(e) {
    const files = Array.from(e.target.files || []);
    e.target.value = "";
    for (const f of files) {
      if (charItems.length >= 4) { toast("最多支持 4 张目标角色图片", "err"); break; }
      charItems.push({ kind: "file", file: f, preview: URL.createObjectURL(f), label: f.name });
    }
    renderCharThumbs();
  }

  function onAddCharFromGallery() {
    const fn = $("#rc-char-gallery-sel").value;
    if (!fn) { toast("请先在下拉框选择一张画廊图片", "err"); return; }
    if (charItems.length >= 4) { toast("最多支持 4 张目标角色图片", "err"); return; }
    const im = galleryImages.find(x => x.filename === fn);
    if (!im) return;
    charItems.push({ kind: "gallery", filename: im.filename, preview: im.url, label: im.filename });
    renderCharThumbs();
  }

  function syncSubtitleUI() {
    const enabled = $("#rc-sub-enabled").checked;
    const zhEl = $("#rc-sub-zh");
    const enEl = $("#rc-sub-en");
    if (enabled && !zhEl.checked && !enEl.checked) zhEl.checked = true;
    zhEl.disabled = !enabled;
    enEl.disabled = !enabled;
    $("#rc-sub-langs").classList.toggle("is-disabled", !enabled);
  }

  async function submitRecastTask(e) {
    e.preventDefault();
    const mode = activeSrcMode();
    const fd = new FormData();
    if (mode === "gallery") {
      if (!srcGalleryItem) { toast("请从画廊选择一个原始视频", "err"); return; }
      fd.append("source_video_gallery", srcGalleryItem.filename);
    } else {
      if (!srcFile) { toast("请先上传原始视频", "err"); return; }
      fd.append("source_video", srcFile, srcFile.name);
    }
    if (!charItems.length) { toast("请至少上传或选择 1 张目标角色图片", "err"); return; }

    const subEnabled = $("#rc-sub-enabled").checked;
    const subZh = $("#rc-sub-zh").checked;
    const subEn = $("#rc-sub-en").checked;
    if (subEnabled && !subZh && !subEn) { toast("请至少勾选一种字幕语言", "err"); return; }

    fd.append("clay_mode", $("#rc-clay-mode").value);
    fd.append("turbo_mode", $("#rc-turbo").value);
    fd.append("duration", $("#rc-duration").value || "0");
    if ($("#rc-seed").value.trim()) fd.append("seed", $("#rc-seed").value.trim());
    fd.append("prompt", $("#rc-prompt").value.trim());
    fd.append("keyframe_makeup", $("#rc-keyframe").checked ? "true" : "false");
    fd.append("anti_liquify", $("#rc-anti-liquify").checked ? "true" : "false");
    fd.append("keep_audio", $("#rc-keep-audio").checked ? "true" : "false");
    fd.append("subtitle_enabled", subEnabled ? "true" : "false");
    fd.append("subtitle_zh", subZh ? "true" : "false");
    fd.append("subtitle_en", subEn ? "true" : "false");

    for (const c of charItems) {
      if (c.kind === "file" && c.file) fd.append("character_images", c.file, c.file.name);
      else if (c.kind === "gallery" && c.filename) fd.append("character_gallery", c.filename);
    }

    $("#rc-submit-btn").disabled = true;
    try {
      const resp = await apiFetch("/api/recast/tasks", { method: "POST", body: fd });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(`白模换角任务已入队 (${data.id})`, "ok");
      await loadTasks();
      ensurePolling();
    } catch (err) { toast(err.message, "err"); }
    finally { $("#rc-submit-btn").disabled = false; }
  }

  function formatSec(sec) {
    const s = Math.max(0, Math.floor(sec || 0));
    const m = Math.floor(s / 60), r = s % 60;
    return m > 0 ? `${m}分${r}秒` : `${r}秒`;
  }

  function formatEtaText(t, deltaSec) {
    const prev = etaStatusByTask.get(t.id);
    const serverEta = typeof t.eta_seconds === "number" ? t.eta_seconds : -1;
    if (!prev || prev.status !== t.status || prev.stage !== t.stage || prev.serverEta !== serverEta) {
      etaCeilingByTask.delete(t.id);
    }
    etaStatusByTask.set(t.id, { status: t.status, stage: t.stage, serverEta });

    if (t.status === "queued") return "等待调度";
    if (serverEta >= 0) {
      let rem = Math.max(0, serverEta - deltaSec);
      if (etaCeilingByTask.has(t.id)) rem = Math.min(rem, etaCeilingByTask.get(t.id));
      etaCeilingByTask.set(t.id, rem);
      if (rem > 0) return formatSec(rem);
      return t.stage === "decoding" ? "即将完成" : "当前步计算中…";
    }
    return t.stage === "decoding" ? "即将完成" : "估算中";
  }

  function taskSignature(t) {
    return [
      t.status, t.stage, t.stage_label, t.progress, t.step, t.total_steps, t.step_rate, t.eta_seconds,
      t.queue_position, t.elapsed_ms, t.error, t.params?.whitemodel_url, t.params?.keyframe_url,
      t.params?.keyframe_note, t.params?.whitemodel_note, t.params?.expanded_prompt, t.result?.item?.url
    ].join("|");
  }

  function buildTaskCardHTML(t) {
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "处理中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 0)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 5) : pct);
    const stageLabel = t.stage_label || stLabel;
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
    const clayUrl = t.params?.whitemodel_url || t.result?.whitemodel_item?.url || "";
    const kfUrl = t.params?.keyframe_url || t.result?.keyframe_item?.url || "";
    const origUrl = t.params?.orig_video_url || "";
    const expandedPrompt = t.params?.expanded_prompt || "";

    const chips = [];
    if (t.status === "queued" && t.queue_position > 0) chips.push(`<span class="task-meta-chip">排队 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    if (t.total_steps > 0) chips.push(`<span class="task-meta-chip">H3 <strong>${t.step || 0}/${t.total_steps} 步</strong></span>`);
    if (t.step_rate) chips.push(`<span class="task-meta-chip">速率 <strong>${esc(t.step_rate)}</strong></span>`);
    if (t.params?.clay_mode) chips.push(`<span class="task-meta-chip">白模 <strong>${esc(t.params.clay_mode)}</strong></span>`);
    if (kfUrl) chips.push(`<span class="task-meta-chip subtitle-chip-ok">🎨 <strong>定妆首帧就绪</strong></span>`);

    const midPreview = (clayUrl || kfUrl) ? `
      <div class="recast-triple-grid">
        ${origUrl ? `<div class="recast-media-cell"><div class="recast-cell-title">原始视频</div><video controls muted playsinline preload="metadata" src="${esc(origUrl)}"></video></div>` : ""}
        ${clayUrl ? `<div class="recast-media-cell"><div class="recast-cell-title">3D 白模驱动</div><video controls muted playsinline preload="metadata" src="${esc(clayUrl)}"></video></div>` : ""}
        ${item ? `<div class="recast-media-cell is-final"><div class="recast-cell-title">✨ 换角成片</div><video controls playsinline preload="metadata" src="${esc(item.url)}"></video></div>` : ""}
        ${kfUrl ? `<div class="recast-media-cell"><div class="recast-cell-title">定妆首帧</div><img src="${esc(kfUrl)}" alt="定妆首帧" /></div>` : ""}
      </div>` : (item ? `<div><video controls playsinline preload="metadata" src="${esc(item.url)}" style="width:100%;max-height:360px;border-radius:8px;background:#000"></video></div>` : "");

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>${esc(t.params?.clay_mode || "subject_clay")} · ${t.params?.num_inference_steps || 9}步</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-elapsed-id="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-eta-id="${esc(t.id)}">${formatEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm rc-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
        </div>
      </div>
      <div class="task-progress-box">
        <div class="task-progress-row">
          <div class="task-progress-track"><div class="task-progress-fill is-${esc(t.status)}" style="width:${barW}%"></div></div>
          <span class="task-progress-pct">${pct}%</span>
        </div>
        <div class="task-progress-meta">
          <span class="task-stage-label"><span class="task-stage-dot is-${esc(t.status)}"></span>${esc(stageLabel)}</span>
          ${chips.join("")}
        </div>
      </div>
      <div style="font-size:13px">${esc(t.prompt)}</div>
      ${t.params?.whitemodel_note ? `<div class="task-expand-warn">${esc(t.params.whitemodel_note)}</div>` : ""}
      ${t.params?.keyframe_note ? `<div class="task-expand-warn">${esc(t.params.keyframe_note)}</div>` : ""}
      ${expandedPrompt ? `<details class="task-expanded-box"><summary>✨ 查看实际送入 H3 Ref2VA 的多模态指令</summary><div class="task-expanded-text">${esc(expandedPrompt)}</div></details>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${midPreview}
      ${item ? `<div class="row" style="flex-wrap:wrap">
        <a class="btn btn-sm btn-primary" href="${esc(item.url)}" download="${esc(item.filename)}">下载换角成片</a>
        ${clayUrl ? `<a class="btn btn-sm" href="${esc(clayUrl)}" download>下载白模视频</a>` : ""}
        <button type="button" class="btn btn-sm rc-sync-play">▶ 同步对比播放</button>
        <button type="button" class="btn btn-sm rc-del" data-id="${esc(t.id)}">删除记录</button>
        <button type="button" class="btn btn-danger btn-sm rc-del-file" data-id="${esc(t.id)}">删除含文件</button>
        <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)}</span></div>`
      : (!isActive ? `<div class="row"><button type="button" class="btn btn-sm rc-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  async function loadTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=recast");
      if (!resp.ok) return;
      const { tasks = [] } = await resp.json();
      lastTasks = tasks;
      lastSyncAt = Date.now();
      renderTasks(tasks);
      if (tasks.some(t => t.status === "queued" || t.status === "running")) ensurePolling();
      else stopPolling();
    } catch (_) {}
  }

  function renderTasks(tasks) {
    const box = $("#rc-task-list");
    if (!tasks.length) {
      cardSigs.clear();
      etaCeilingByTask.clear();
      etaStatusByTask.clear();
      box.innerHTML = `<div style="color:var(--text-muted)">暂无白模换角任务。提交后将在此实时显示「3D 白模生成 → 首帧定妆 → 多模态指令合成 → H3 渲染」完整流水线及三联对比预览。</div>`;
      return;
    }
    const existing = new Map();
    box.querySelectorAll(".task-card[data-task-id]").forEach(el => existing.set(el.dataset.taskId, el));
    const keepIds = new Set(tasks.map(t => t.id));
    for (const [id, el] of existing) {
      if (!keepIds.has(id)) { el.remove(); cardSigs.delete(id); etaCeilingByTask.delete(id); etaStatusByTask.delete(id); }
    }
    tasks.forEach(t => {
      if (t.status !== "queued" && t.status !== "running") { etaCeilingByTask.delete(t.id); etaStatusByTask.delete(t.id); }
    });
    if (!existing.size) box.innerHTML = "";

    tasks.forEach((t, idx) => {
      const sig = taskSignature(t);
      let card = existing.get(t.id);
      if (!card) { card = document.createElement("div"); card.dataset.taskId = t.id; }
      if (cardSigs.get(t.id) !== sig) {
        card.className = `task-card task-status-${t.status}`;
        card.innerHTML = buildTaskCardHTML(t);
        card.querySelectorAll(".rc-cancel").forEach(b => b.addEventListener("click", async () => {
          await apiFetch(`/api/tasks/${encodeURIComponent(b.dataset.id)}`, { method: "DELETE" }); toast("已请求取消任务"); loadTasks();
        }));
        card.querySelectorAll(".rc-del").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, false)));
        card.querySelectorAll(".rc-del-file").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, true)));
        card.querySelectorAll(".rc-sync-play").forEach(b => b.addEventListener("click", () => {
          card.querySelectorAll("video").forEach(v => { v.currentTime = 0; v.play().catch(() => {}); });
        }));
        cardSigs.set(t.id, sig);
      }
      if (box.children[idx] !== card) box.insertBefore(card, box.children[idx] || null);
    });
  }

  async function deleteTask(id, deleteFile) {
    if (deleteFile && !confirm("确认同时删除该任务记录及磁盘换角成片？")) return;
    try {
      const resp = await apiFetch(`/api/tasks/${encodeURIComponent(id)}${deleteFile ? "?delete_file=1" : ""}`, { method: "DELETE" });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(deleteFile ? "已删除记录与成片文件" : "已删除任务记录", "ok");
      loadTasks();
    } catch (err) { toast("删除失败：" + err.message, "err"); }
  }

  async function clearFinishedTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=recast", { method: "DELETE" });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(data.deleted > 0 ? `已清空 ${data.deleted} 条已结束任务` : "暂无可清空任务", "ok");
      loadTasks();
    } catch (err) { toast("清空失败：" + err.message, "err"); }
  }

  function tickSmoothClocks() {
    if (!lastTasks.length) return;
    const deltaSec = Math.max(0, Math.floor((Date.now() - lastSyncAt) / 1000));
    for (const t of lastTasks) {
      if (t.status !== "queued" && t.status !== "running") continue;
      if (t.status === "running") {
        const baseElapsed = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
        const elEl = document.querySelector(`[data-elapsed-id="${CSS.escape(t.id)}"]`);
        if (elEl) elEl.textContent = formatSec(baseElapsed + deltaSec);
      }
      const etaEl = document.querySelector(`[data-eta-id="${CSS.escape(t.id)}"]`);
      if (etaEl) etaEl.textContent = formatEtaText(t, deltaSec);
    }
  }

  function ensurePolling() {
    if (!pollTimer) pollTimer = setInterval(loadTasks, 2000);
    if (!tickTimer) tickTimer = setInterval(tickSmoothClocks, 1000);
  }
  function stopPolling() {
    if (pollTimer) { clearInterval(pollTimer); pollTimer = null; }
    if (tickTimer) { clearInterval(tickTimer); tickTimer = null; }
  }

  document.addEventListener("DOMContentLoaded", renderPane);
  document.addEventListener("srvor:ready", () => { loadGalleryAssets(); loadTasks(); });
  document.addEventListener("srvor:tab", e => { if (e.detail === "recast") { loadGalleryAssets(); loadTasks(); } });
})();
