(() => {
  const { $, esc, toast, formatDuration, formatSec, formatBytes, apiFetch, openLightbox, triggerNpu5Switch, refreshNpu5Status, refreshStatus, compressImageFile, mountLoraPicker, formatLoraChip, state } = window.SRVOR;
  const SIZE_PRESETS = [
    ["auto", "自动匹配参考图比例（推荐）"],
    ["1024x1024", "1:1 方形 (1024×1024)"],
    ["1280x720", "16:9 横屏 (1280×720)"],
    ["720x1280", "9:16 竖屏 (720×1280)"],
    ["1344x768", "16:9 宽屏 (1344×768)"],
    ["768x1344", "9:16 竖屏高清 (768×1344)"],
  ];
  let refFiles = [];
  let pollTimer = null;
  let tickTimer = null;
  let switchPollTimer = null;
  let lastTasks = [];
  let lastSyncAt = 0;
  let loraPicker = null;
  const cardSigs = new Map();

  function renderPane() {
    const pane = $("#tab-i2i");
    if (!pane) return;
    pane.innerHTML = `
      <div class="page-shell">
        <div id="i2i-mode-banner" class="mode-banner is-standby"></div>
        <div class="grid-2">
          <form id="i2i-form" class="card stack scroll-y">
            <h3 style="margin:0">图生图与语义编辑 · Qwen-Image-Edit-2511</h3>
            <div style="font-size:12px;color:var(--text-muted)">对接 NPU 5 常驻图生图引擎 (:29105)，支持上传 1~4 张参考图进行中文/英文精准改图、风格迁移与多图融合（与 Z-Image-Turbo 共享串行锁防 OOM）。</div>
            <div>
              <label>上传参考图（必填，1~4 张）</label>
              <div class="row" style="gap:8px;margin-bottom:6px">
                <label class="btn btn-sm" style="margin:0;cursor:pointer">选择参考图 (PNG/JPG/WebP)<input id="i2i-refs" type="file" accept="image/png,image/jpeg,image/webp" multiple hidden /></label>
                <label class="row" style="margin:0;cursor:pointer;font-size:12px;color:var(--text-muted);gap:4px" title="默认启用智能高清压缩防止公网慢传；勾选后直传原图"><input id="i2i-raw-image" type="checkbox" style="width:auto;margin:0" />原图无损直传</label>
              </div>
              <div id="i2i-img-hint" style="font-size:12px;color:var(--text-muted);min-height:16px"></div>
              <div id="i2i-ref-thumbs" class="thumb-list" style="margin-top:6px"></div>
            </div>
            <div>
              <label>编辑 / 改图指令 (支持中文/英文)</label>
              <textarea id="i2i-prompt" rows="4" placeholder="例如：保留人物相貌与姿态，将背景更换为傍晚暖光海边栈道，服装改为深蓝色亚麻衬衫..." required></textarea>
            </div>
            <div class="field-grid">
              <div><label>目标尺寸</label><select id="i2i-size">${SIZE_PRESETS.map(([v, l]) => `<option value="${v}">${l}</option>`).join("")}</select></div>
              <div><label>输出格式</label><select id="i2i-format"><option value="png">PNG (无损)</option><option value="jpeg">JPEG</option><option value="webp">WebP</option></select></div>
            </div>
            <div class="field-grid">
              <div><label>推理步数（留空默认）</label><input id="i2i-steps" type="number" min="1" max="100" placeholder="默认自动" /></div>
              <div><label>随机种子 Seed（留空随机）</label><input id="i2i-seed" type="number" placeholder="留空自动随机" /></div>
            </div>
            <div id="i2i-lora-mount"></div>
            <button type="submit" class="btn btn-primary btn-full" id="i2i-submit-btn">提交图生图编辑任务</button>
          </form>
          <div class="card stack scroll-y">
            <div class="row" style="justify-content:space-between">
              <h3 style="margin:0">实时任务与结果预览</h3>
              <div class="row" style="gap:6px">
                <button type="button" id="i2i-clear-btn" class="btn btn-sm">清空已结束</button>
                <button type="button" id="i2i-refresh-btn" class="btn btn-sm">刷新队列</button>
              </div>
            </div>
            <div id="i2i-task-list" class="stack"></div>
          </div>
        </div>
      </div>`;
    $("#i2i-refs").addEventListener("change", onSelectRefs);
    $("#i2i-form").addEventListener("submit", submitI2ITask);
    $("#i2i-refresh-btn").addEventListener("click", loadTasks);
    $("#i2i-clear-btn").addEventListener("click", clearFinishedTasks);
    loraPicker = mountLoraPicker({
      container: "#i2i-lora-mount",
      target: "i2i",
      promptEl: "#i2i-prompt",
      stepsEl: "#i2i-steps",
    });
    renderBanner();
  }

  function renderBanner() {
    const box = $("#i2i-mode-banner");
    if (!box) return;
    const svc = state.services.qwen_edit || {};
    const n5 = state.npu5 || {};
    const submitBtn = $("#i2i-submit-btn");
    const weightsReady = n5.available ? Boolean(n5.weights_ready?.qwen_edit) : svc.online;

    if (n5.switching) {
      box.className = "mode-banner is-switching";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-switching"><span class="status-led deploying"></span>NPU 5 切换中</span>
          <span class="mode-banner-title">${esc(n5.stage_label || "正在切换模式...")}</span>
        </div>
        <div class="mode-banner-actions"><button type="button" class="btn btn-sm" id="i2i-banner-refresh">刷新进度</button></div>`;
      if (submitBtn) submitBtn.disabled = true;
      ensureSwitchPolling();
    } else if (svc.online) {
      box.className = "mode-banner is-online";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-online"><span class="status-led online"></span>Qwen-Image-Edit-2511 在线</span>
          <span class="mode-banner-title">常驻图生图服务就绪（:29105 · ${svc.latency_ms ?? 0}ms）</span>
          <span class="mode-banner-sub">支持 1~4 张参考图语义编辑 · NPU 5 串行保护</span>
        </div>`;
      if (submitBtn) submitBtn.disabled = false;
      stopSwitchPolling();
    } else if (!weightsReady) {
      box.className = "mode-banner is-standby";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-standby"><span class="status-led standby"></span>权重排队下载中</span>
          <span class="mode-banner-title">模型权重排队下载中（完盘后与 Z-Image-Turbo 同卡常驻自动启用）</span>
          <span class="mode-banner-sub">Qwen-Image-Edit-2511 (57.72 GB) 完盘后无需手工配置即可直接生图</span>
        </div>`;
      if (submitBtn) submitBtn.disabled = true;
      stopSwitchPolling();
    } else if (n5.active_mode === "h3-image-4k") {
      box.className = "mode-banner is-warn";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-standby"><span class="status-led standby"></span>4K 模式占用中</span>
          <span class="mode-banner-title">当前 NPU 5 运行 4K MiniMax-H3-Image，图生图暂待命</span>
        </div>
        <div class="mode-banner-actions"><button type="button" class="btn btn-sm btn-primary" id="i2i-switch-dual-btn">⚡ 切回常驻双模型模式</button></div>`;
      if (submitBtn) submitBtn.disabled = true;
      stopSwitchPolling();
    } else {
      box.className = "mode-banner is-standby";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-standby"><span class="status-led deploying"></span>加载/待启动</span>
          <span class="mode-banner-title">Qwen-Image-Edit-2511 (:29105) ${esc(svc.error || "服务启动中")}</span>
        </div>`;
      if (submitBtn) submitBtn.disabled = false;
      stopSwitchPolling();
    }

    $("#i2i-banner-refresh", box)?.addEventListener("click", () => { refreshNpu5Status(); refreshStatus(); });
    $("#i2i-switch-dual-btn", box)?.addEventListener("click", async () => {
      try {
        await triggerNpu5Switch("dual-resident");
        toast("已触发切回常驻模式，正在释放 4K 显存…", "ok");
        ensureSwitchPolling();
      } catch (err) { toast(err.message, "err"); }
    });
  }

  async function onSelectRefs(e) {
    const files = Array.from(e.target.files || []);
    if (!files.length) return;
    const lossless = Boolean($("#i2i-raw-image")?.checked);
    const hint = $("#i2i-img-hint");
    if (hint) hint.textContent = lossless ? "正在读取原图..." : "正在智能高清优化参考图...";
    for (const f of files) {
      if (refFiles.length >= 4) { toast("图生图最多支持上传 4 张参考图", "err"); break; }
      if (f.size > 20 * 1024 * 1024) { toast(`${f.name} 超过 20MB 限制`, "err"); continue; }
      const item = await compressImageFile(f, { lossless });
      refFiles.push(item);
    }
    e.target.value = "";
    renderRefThumbs();
  }

  function renderRefThumbs() {
    const box = $("#i2i-ref-thumbs");
    if (!box) return;
    box.innerHTML = refFiles.map((r, i) => {
      const badge = r.compressed ? formatBytes(r.finalSize) : (r.mode === "raw" ? "原图" : formatBytes(r.finalSize));
      const tip = r.compressed
        ? `图 ${i + 1}: 已优化 ${formatBytes(r.origSize)} → ${formatBytes(r.finalSize)}`
        : `图 ${i + 1}: ${r.file.name} (${formatBytes(r.finalSize)})`;
      return `<div class="thumb-chip" title="${esc(tip)}"><img src="${r.preview}" /><span style="position:absolute;left:2px;right:2px;bottom:2px;background:rgba(0,0,0,0.68);color:#fff;font-size:10px;padding:1px 3px;border-radius:4px;text-align:center;pointer-events:none;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${esc(badge)}</span><button type="button" data-idx="${i}">×</button></div>`;
    }).join("");
    box.querySelectorAll("button").forEach(b => b.addEventListener("click", () => {
      const [removed] = refFiles.splice(Number(b.dataset.idx), 1);
      if (removed) URL.revokeObjectURL(removed.preview);
      renderRefThumbs();
    }));
    const hint = $("#i2i-img-hint");
    if (!hint) return;
    if (!refFiles.length) { hint.textContent = ""; return; }
    const origSum = refFiles.reduce((s, x) => s + (x.origSize || 0), 0);
    const finalSum = refFiles.reduce((s, x) => s + (x.finalSize || 0), 0);
    const anyOpt = refFiles.some(x => x.compressed);
    hint.textContent = `已选 ${refFiles.length} / 4 张参考图 · ${anyOpt ? `已优化 ${formatBytes(origSum)} → ${formatBytes(finalSum)}` : formatBytes(finalSum)}`;
  }

  async function submitI2ITask(e) {
    e.preventDefault();
    const prompt = $("#i2i-prompt").value.trim();
    if (!prompt) return;
    if (!refFiles.length) { toast("请至少上传 1 张参考图（最多 4 张）", "err"); return; }
    const fd = new FormData();
    fd.append("prompt", prompt);
    const size = $("#i2i-size").value;
    if (size && size !== "auto") fd.append("size", size);
    fd.append("output_format", $("#i2i-format").value);
    if ($("#i2i-seed").value.trim()) fd.append("seed", $("#i2i-seed").value.trim());
    if ($("#i2i-steps").value.trim()) fd.append("num_inference_steps", $("#i2i-steps").value.trim());
    const loraSel = loraPicker ? loraPicker.getSelection() : { lora_id: "", lora_scale: null };
    if (loraSel.lora_id) {
      fd.append("lora_id", loraSel.lora_id);
      if (Number.isFinite(loraSel.lora_scale)) fd.append("lora_scale", String(loraSel.lora_scale));
    }
    refFiles.forEach(r => fd.append("images", r.file, r.file.name));

    $("#i2i-submit-btn").disabled = true;
    try {
      const resp = await apiFetch("/api/i2i/tasks", { method: "POST", body: fd });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast("图生图编辑任务已提交，正在后台执行", "ok");
      await loadTasks();
      ensurePolling();
    } catch (err) { toast(err.message, "err"); }
    finally { renderBanner(); }
  }

  async function loadTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=qwen_edit");
      if (!resp.ok) return;
      const { tasks = [] } = await resp.json();
      lastTasks = tasks;
      lastSyncAt = Date.now();
      renderTasks(tasks);
      if (tasks.some(t => t.status === "queued" || t.status === "running")) ensurePolling();
      else stopPolling();
    } catch (_) {}
  }

  function formatEtaText(t, deltaSec) {
    if (t.status === "queued") return "等待调度";
    if (t.stage === "decoding") return "即将完成";
    if (typeof t.eta_seconds === "number" && t.eta_seconds >= 0) {
      const rem = Math.max(0, t.eta_seconds - deltaSec);
      return rem > 0 ? formatSec(rem) : "即将完成";
    }
    return "估算中";
  }

  function taskSignature(t) {
    return [t.status, t.stage, t.stage_label, t.progress, t.step, t.total_steps, t.step_rate, t.eta_seconds, t.queue_position, t.elapsed_ms, t.error, t.params?.seed, t.params?.lora_id, t.params?.lora_name, t.params?.lora_effect, t.params?.lora_scale, t.result?.item?.url].join("|");
  }

  function buildTaskCardHTML(t) {
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "编辑中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 0)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 5) : pct);
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
    const chips = [];
    if (t.status === "queued" && t.queue_position > 0) chips.push(`<span class="task-meta-chip">NPU 5 排队 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    if (t.total_steps > 0) chips.push(`<span class="task-meta-chip">步数 <strong>${isActive ? `第 ${t.step || 0} / ${t.total_steps}` : `共 ${t.total_steps}`} 步</strong></span>`);
    if (t.step_rate) chips.push(`<span class="task-meta-chip">速率 <strong>${esc(t.step_rate)}</strong></span>`);
    const loraChip = formatLoraChip(t.params);
    if (loraChip) chips.push(loraChip);
    const refTag = t.params?.ref_count ? `${t.params.ref_count} 图参考` : "图生图";
    const seedTag = t.params?.seed ? ` · seed ${esc(t.params.seed)}` : "";

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>Qwen-Edit · ${refTag}${seedTag}</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-i2i-elapsed="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-i2i-eta="${esc(t.id)}">${formatEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm i2i-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
        </div>
      </div>
      <div class="task-progress-box">
        <div class="task-progress-row">
          <div class="task-progress-track"><div class="task-progress-fill is-${esc(t.status)}" style="width:${barW}%"></div></div>
          <span class="task-progress-pct">${pct}%</span>
        </div>
        <div class="task-progress-meta">
          <span class="task-stage-label"><span class="task-stage-dot is-${esc(t.status)}"></span>${esc(t.stage_label || stLabel)}</span>
          ${chips.join("")}
        </div>
      </div>
      <div style="font-size:13px">${esc(t.prompt)}</div>
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div><img src="${esc(item.url)}" style="max-width:100%;max-height:360px;border-radius:8px;cursor:pointer" class="i2i-zoom" />
        <div class="row" style="margin-top:8px;flex-wrap:wrap"><a class="btn btn-sm btn-primary" href="${esc(item.url)}" download="${esc(item.filename)}">下载原图</a>
        <button type="button" class="btn btn-sm i2i-del" data-id="${esc(t.id)}">删除记录</button>
        <button type="button" class="btn btn-danger btn-sm i2i-del-file" data-id="${esc(t.id)}">删除含文件</button>
        <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)}</span></div></div>`
      : (!isActive ? `<div class="row" style="margin-top:6px"><button type="button" class="btn btn-sm i2i-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  function renderTasks(tasks) {
    const box = $("#i2i-task-list");
    if (!box) return;
    if (!tasks.length) {
      cardSigs.clear();
      box.innerHTML = `<div style="color:var(--text-muted)">暂无图生图任务。上传 1~4 张参考图并输入修改指令，结果将自动归档至作品画廊。</div>`;
      return;
    }
    const existing = new Map();
    box.querySelectorAll(".task-card[data-task-id]").forEach(el => existing.set(el.dataset.taskId, el));
    const keepIds = new Set(tasks.map(t => t.id));
    for (const [id, el] of existing) {
      if (!keepIds.has(id)) { el.remove(); cardSigs.delete(id); }
    }
    if (!existing.size) box.innerHTML = "";
    tasks.forEach((t, idx) => {
      const sig = taskSignature(t);
      let card = existing.get(t.id);
      if (!card) { card = document.createElement("div"); card.dataset.taskId = t.id; }
      if (cardSigs.get(t.id) !== sig) {
        card.className = `task-card task-status-${t.status}`;
        card.innerHTML = buildTaskCardHTML(t);
        card.querySelectorAll(".i2i-zoom").forEach(img => img.addEventListener("click", () => openLightbox(`<img src="${img.src}" />`)));
        card.querySelectorAll(".i2i-cancel").forEach(b => b.addEventListener("click", async () => {
          await apiFetch(`/api/tasks/${b.dataset.id}`, { method: "DELETE" }); toast("已请求取消任务"); loadTasks();
        }));
        card.querySelectorAll(".i2i-del").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, false)));
        card.querySelectorAll(".i2i-del-file").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, true)));
        cardSigs.set(t.id, sig);
      }
      if (box.children[idx] !== card) box.insertBefore(card, box.children[idx] || null);
    });
  }

  async function deleteTask(id, deleteFile) {
    if (deleteFile && !confirm("确认同时删除该任务记录以及磁盘原图和画廊条目？此操作不可撤销。")) return;
    try {
      const resp = await apiFetch(`/api/tasks/${encodeURIComponent(id)}${deleteFile ? "?delete_file=1" : ""}`, { method: "DELETE" });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(deleteFile ? "已删除任务记录及作品文件" : "已删除任务记录", "ok");
      loadTasks();
    } catch (err) { toast("删除失败：" + err.message, "err"); }
  }

  async function clearFinishedTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=qwen_edit", { method: "DELETE" });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(data.deleted > 0 ? `已清空 ${data.deleted} 条已结束任务记录` : "暂无可清空的已结束任务", "ok");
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
        const el = document.querySelector(`[data-i2i-elapsed="${CSS.escape(t.id)}"]`);
        if (el) el.textContent = formatSec(baseElapsed + deltaSec);
      }
      const eta = document.querySelector(`[data-i2i-eta="${CSS.escape(t.id)}"]`);
      if (eta) eta.textContent = formatEtaText(t, deltaSec);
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
  function ensureSwitchPolling() {
    if (switchPollTimer) return;
    switchPollTimer = setInterval(async () => {
      const n5 = await refreshNpu5Status();
      if (n5 && !n5.switching) { stopSwitchPolling(); await refreshStatus(); }
    }, 2500);
  }
  function stopSwitchPolling() {
    if (switchPollTimer) { clearInterval(switchPollTimer); switchPollTimer = null; }
  }

  document.addEventListener("DOMContentLoaded", renderPane);
  document.addEventListener("srvor:ready", () => { renderBanner(); loadTasks(); });
  document.addEventListener("srvor:status", renderBanner);
  document.addEventListener("srvor:npu5", renderBanner);
  document.addEventListener("srvor:tab", e => { if (e.detail === "i2i") { renderBanner(); loadTasks(); } });
})();
