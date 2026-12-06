(() => {
  const { $, esc, toast, formatDuration, formatSec, apiFetch, openLightbox, switchTab, triggerNpu5Switch, refreshNpu5Status, refreshStatus, mountLoraPicker, formatLoraChip, state } = window.SRVOR;
  const SIZE_PRESETS = [
    ["1024x1024", "1:1 方形 (1024×1024 · 推荐)"],
    ["1280x720", "16:9 横屏 (1280×720)"],
    ["720x1280", "9:16 竖屏 (720×1280)"],
    ["1344x768", "16:9 宽屏 (1344×768)"],
    ["768x1344", "9:16 竖屏高清 (768×1344)"],
    ["1152x896", "4:3 横构图 (1152×896)"],
    ["896x1152", "3:4 人像竖构图 (896×1152)"],
    ["1536x1024", "3:2 宽幅摄影 (1536×1024)"],
    ["1024x1536", "2:3 海报竖幅 (1024×1536)"],
  ];
  let pollTimer = null;
  let tickTimer = null;
  let switchPollTimer = null;
  let lastTasks = [];
  let lastSyncAt = 0;
  let origPromptBackup = "";
  let lastPreviewExpanded = "";
  let loraPicker = null;
  const cardSigs = new Map();

  function renderPane() {
    const pane = $("#tab-t2i");
    if (!pane) return;
    pane.innerHTML = `
      <div class="page-shell">
        <div id="t2i-mode-banner" class="mode-banner is-standby"></div>
        <div class="grid-2">
          <form id="t2i-form" class="card stack scroll-y">
            <h3 style="margin:0">极速文生图 · Z-Image-Turbo</h3>
            <div style="font-size:12px;color:var(--text-muted)">对接 NPU 5 常驻引擎 Z-Image-Turbo (:29103)，原生中文理解极强，默认 9 步 + guidance_scale=0.0，1024×1024 约 4 秒出图。</div>
            <div>
              <label>画面描述词 (支持原生中文/英文直出)</label>
              <textarea id="t2i-prompt" rows="4" placeholder="例如：杭州西湖断桥残雪，清晨薄雾与金色朝霞，电影级写实摄影..." required></textarea>
              <div class="prompt-expand-bar">
                <label class="prompt-expand-toggle"><input id="t2i-auto-expand" type="checkbox" /><span>✨ AI 中文扩写（调用 Qwen3.8-27B 扩写中文提示词）</span></label>
                <div class="prompt-expand-actions">
                  <button type="button" class="btn btn-sm" id="t2i-expand-btn">✨ 一键润色预览</button>
                  <button type="button" class="btn btn-sm hidden" id="t2i-restore-btn">恢复原文</button>
                </div>
              </div>
            </div>
            <div class="field-grid">
              <div><label>尺寸 / 比例预设</label><select id="t2i-size">${SIZE_PRESETS.map(([v, l]) => `<option value="${v}">${l}</option>`).join("")}</select></div>
              <div><label>输出格式</label><select id="t2i-format"><option value="png">PNG (无损)</option><option value="jpeg">JPEG</option><option value="webp">WebP</option></select></div>
            </div>
            <div class="field-grid">
              <div><label>推理步数 (默认 9)</label><input id="t2i-steps" type="number" min="1" max="50" value="9" /></div>
              <div><label>引导系数 Guidance (默认 0.0)</label><input id="t2i-guidance" type="number" step="0.1" min="0" max="15" value="0.0" /></div>
            </div>
            <div>
              <label>随机种子 Seed（留空每次自动随机）</label>
              <input id="t2i-seed" type="number" placeholder="留空自动生成随机正整数" />
            </div>
            <div id="t2i-lora-mount"></div>
            <button type="submit" class="btn btn-primary btn-full" id="t2i-submit-btn">立即生成图像</button>
          </form>
          <div class="card stack scroll-y">
            <div class="row" style="justify-content:space-between">
              <h3 style="margin:0">实时任务与结果预览</h3>
              <div class="row" style="gap:6px">
                <button type="button" id="t2i-clear-btn" class="btn btn-sm">清空已结束</button>
                <button type="button" id="t2i-refresh-btn" class="btn btn-sm">刷新队列</button>
              </div>
            </div>
            <div id="t2i-task-list" class="stack"></div>
          </div>
        </div>
      </div>`;
    $("#t2i-form").addEventListener("submit", submitT2ITask);
    $("#t2i-refresh-btn").addEventListener("click", loadTasks);
    $("#t2i-clear-btn").addEventListener("click", clearFinishedTasks);
    $("#t2i-expand-btn").addEventListener("click", previewExpand);
    $("#t2i-restore-btn").addEventListener("click", () => {
      if (origPromptBackup) $("#t2i-prompt").value = origPromptBackup;
      lastPreviewExpanded = "";
      $("#t2i-restore-btn").classList.add("hidden");
    });
    loraPicker = mountLoraPicker({
      container: "#t2i-lora-mount",
      target: "t2i",
      promptEl: "#t2i-prompt",
      stepsEl: "#t2i-steps",
    });
    renderBanner();
  }

  function renderBanner() {
    const box = $("#t2i-mode-banner");
    if (!box) return;
    const svc = state.services.z_image || {};
    const n5 = state.npu5 || {};
    const submitBtn = $("#t2i-submit-btn");

    if (n5.switching) {
      box.className = "mode-banner is-switching";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-switching"><span class="status-led deploying"></span>NPU 5 模式切换中</span>
          <span class="mode-banner-title">${esc(n5.stage_label || n5.stage || "切换执行中...")}</span>
          <span class="mode-banner-sub">目标模式：${n5.target_mode === "h3-image-4k" ? "4K MiniMax-H3-Image" : "常驻极速文生图"}</span>
        </div>
        <div class="mode-banner-actions"><button type="button" class="btn btn-sm" id="t2i-banner-refresh">刷新进度</button></div>`;
      if (submitBtn) submitBtn.disabled = true;
      ensureSwitchPolling();
    } else if (n5.active_mode === "h3-image-4k" && !svc.online) {
      box.className = "mode-banner is-warn";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-standby"><span class="status-led standby"></span>4K 模式占用中</span>
          <span class="mode-banner-title">当前 NPU 5 正在运行 4K MiniMax-H3-Image</span>
          <span class="mode-banner-sub">切回常驻模式后约 90 秒恢复 Z-Image-Turbo 极速出图并释放 ~100GB 主机内存</span>
        </div>
        <div class="mode-banner-actions">
          <button type="button" class="btn btn-sm btn-primary" id="t2i-switch-dual-btn">⚡ 切回常驻极速文生图</button>
          <button type="button" class="btn btn-sm" id="t2i-goto-4k-btn">前往 4K 页面</button>
        </div>`;
      if (submitBtn) submitBtn.disabled = true;
      stopSwitchPolling();
    } else if (svc.online) {
      box.className = "mode-banner is-online";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-online"><span class="status-led online"></span>Z-Image-Turbo 在线</span>
          <span class="mode-banner-title">常驻极速文生图就绪（:29103 · ${svc.latency_ms ?? 0}ms）</span>
          <span class="mode-banner-sub">原生中文直出 ~4 秒 · NPU 5 独立隔离</span>
        </div>
        <div class="mode-banner-actions">
          <button type="button" class="btn btn-sm" id="t2i-launch-4k-btn">需要原生 4K / 16 图精绘？按需拉起 MiniMax-H3-Image</button>
        </div>`;
      if (submitBtn) submitBtn.disabled = false;
      stopSwitchPolling();
    } else {
      box.className = "mode-banner is-standby";
      box.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-standby"><span class="status-led deploying"></span>等待就绪</span>
          <span class="mode-banner-title">Z-Image-Turbo (:29103) ${esc(svc.error || "正在检测或启动中")}</span>
        </div>
        <div class="mode-banner-actions">
          <button type="button" class="btn btn-sm" id="t2i-launch-4k-btn">需要原生 4K / 16 图精绘？按需拉起 MiniMax-H3-Image</button>
        </div>`;
      if (submitBtn) submitBtn.disabled = false;
      stopSwitchPolling();
    }

    $("#t2i-banner-refresh", box)?.addEventListener("click", () => { refreshNpu5Status(); refreshStatus(); });
    $("#t2i-goto-4k-btn", box)?.addEventListener("click", () => switchTab("image"));
    $("#t2i-launch-4k-btn", box)?.addEventListener("click", () => {
      if (!confirm("按需拉起 4K MiniMax-H3-Image 将暂停常驻文生图约 2.8 分钟以释放 NPU 5 显存，确认跳转并立即开始加载？")) return;
      switchTab("image", { autoLoad4K: true });
    });
    $("#t2i-switch-dual-btn", box)?.addEventListener("click", async () => {
      try {
        await triggerNpu5Switch("dual-resident");
        toast("已触发切回常驻极速文生图，正在释放 4K 显存并启动 Z-Image-Turbo…", "ok");
        ensureSwitchPolling();
      } catch (err) { toast(err.message, "err"); }
    });
  }

  async function previewExpand() {
    const ta = $("#t2i-prompt");
    const raw = ta.value.trim();
    if (!raw) { toast("请先输入画面描述词", "err"); return; }
    const btn = $("#t2i-expand-btn");
    btn.disabled = true;
    btn.textContent = "润色中…";
    try {
      const resp = await apiFetch("/api/prompt/expand", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prompt: raw, mode: "z_image_zh", ref_count: 0 }),
      });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      origPromptBackup = raw;
      lastPreviewExpanded = data.expanded_prompt || "";
      ta.value = lastPreviewExpanded;
      $("#t2i-restore-btn").classList.remove("hidden");
      toast(`Qwen3.8 中文扩写完成 (${((data.elapsed_ms || 0) / 1000).toFixed(1)}s)`, "ok");
    } catch (err) { toast("提示词润色失败：" + err.message, "err"); }
    finally { btn.disabled = false; btn.textContent = "✨ 一键润色预览"; }
  }

  async function submitT2ITask(e) {
    e.preventDefault();
    const prompt = $("#t2i-prompt").value.trim();
    if (!prompt) return;
    const steps = Math.max(1, Math.min(50, Math.floor(Number($("#t2i-steps").value) || 9)));
    const guidance = Number($("#t2i-guidance").value);
    const body = {
      prompt,
      size: $("#t2i-size").value,
      output_format: $("#t2i-format").value,
      num_inference_steps: steps,
      guidance_scale: Number.isFinite(guidance) && guidance >= 0 ? guidance : 0.0,
      auto_expand: $("#t2i-auto-expand").checked && prompt !== lastPreviewExpanded,
    };
    const seedVal = $("#t2i-seed").value.trim();
    if (seedVal) body.seed = seedVal;
    const loraSel = loraPicker ? loraPicker.getSelection() : { lora_id: "", lora_scale: null };
    if (loraSel.lora_id) {
      body.lora_id = loraSel.lora_id;
      if (Number.isFinite(loraSel.lora_scale)) body.lora_scale = loraSel.lora_scale;
    }

    $("#t2i-submit-btn").disabled = true;
    try {
      const resp = await apiFetch("/api/t2i/tasks", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(body),
      });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast("文生图任务已提交，Z-Image-Turbo 极速渲染中", "ok");
      await loadTasks();
      ensurePolling();
    } catch (err) { toast(err.message, "err"); }
    finally { renderBanner(); }
  }

  async function loadTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=z_image");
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
    return [t.status, t.stage, t.stage_label, t.progress, t.step, t.total_steps, t.step_rate, t.eta_seconds, t.queue_position, t.elapsed_ms, t.error, t.params?.seed, t.params?.lora_id, t.params?.lora_name, t.params?.lora_effect, t.params?.lora_scale, t.params?.expanded_prompt, t.params?.expand_note, t.result?.item?.url].join("|");
  }

  function buildTaskCardHTML(t) {
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "渲染中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 0)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 10) : pct);
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
    const chips = [];
    if (t.status === "queued" && t.queue_position > 0) chips.push(`<span class="task-meta-chip">NPU 5 排队 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    if (t.total_steps > 0) chips.push(`<span class="task-meta-chip">步数 <strong>${t.step > 0 && isActive ? `第 ${t.step} / ${t.total_steps}` : `共 ${t.total_steps}`} 步</strong></span>`);
    if (t.step_rate) chips.push(`<span class="task-meta-chip">速率 <strong>${esc(t.step_rate)}</strong></span>`);
    const loraChip = formatLoraChip(t.params);
    if (loraChip) chips.push(loraChip);
    const seedTag = t.params?.seed ? ` · seed ${esc(t.params.seed)}` : "";
    const exactSec = t.elapsed_ms > 0 ? `${(t.elapsed_ms / 1000).toFixed(2)}s` : formatDuration(t.elapsed_ms);

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>Z-Image-Turbo · ${esc(t.params?.size || "1024x1024")}${seedTag}</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-t2i-elapsed="${esc(t.id)}">${t.status === "succeeded" ? exactSec : formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-t2i-eta="${esc(t.id)}">${formatEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm t2i-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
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
      ${t.params?.expanded_prompt ? `<details class="task-expanded-box"><summary>查看 Qwen3.8 中文扩写提示词</summary><div class="task-expanded-text">${esc(t.params.expanded_prompt)}</div></details>` : ""}
      ${t.params?.expand_note ? `<div class="task-expand-warn">${esc(t.params.expand_note)}</div>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div><img src="${esc(item.url)}" style="max-width:100%;max-height:360px;border-radius:8px;cursor:pointer" class="t2i-zoom" />
        <div class="row" style="margin-top:8px;flex-wrap:wrap"><a class="btn btn-sm btn-primary" href="${esc(item.url)}" download="${esc(item.filename)}">下载原图</a>
        <button type="button" class="btn btn-sm t2i-del" data-id="${esc(t.id)}">删除记录</button>
        <button type="button" class="btn btn-danger btn-sm t2i-del-file" data-id="${esc(t.id)}">删除含文件</button>
        <span style="font-size:12px;color:var(--text-muted)">总耗时 ${exactSec}${t.total_steps > 0 ? ` · ${t.total_steps} 步` : ""}</span></div></div>`
      : (!isActive ? `<div class="row" style="margin-top:6px"><button type="button" class="btn btn-sm t2i-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  function renderTasks(tasks) {
    const box = $("#t2i-task-list");
    if (!box) return;
    if (!tasks.length) {
      cardSigs.clear();
      box.innerHTML = `<div style="color:var(--text-muted)">暂无极速文生图任务，输入中文描述即可在约 4 秒内生成高清作品并自动归档至画廊。</div>`;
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
        card.querySelectorAll(".t2i-zoom").forEach(img => img.addEventListener("click", () => openLightbox(`<img src="${img.src}" />`)));
        card.querySelectorAll(".t2i-cancel").forEach(b => b.addEventListener("click", async () => {
          await apiFetch(`/api/tasks/${b.dataset.id}`, { method: "DELETE" }); toast("已请求取消任务"); loadTasks();
        }));
        card.querySelectorAll(".t2i-del").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, false)));
        card.querySelectorAll(".t2i-del-file").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, true)));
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
      const resp = await apiFetch("/api/tasks?kind=z_image", { method: "DELETE" });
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
        const el = document.querySelector(`[data-t2i-elapsed="${CSS.escape(t.id)}"]`);
        if (el) el.textContent = formatSec(baseElapsed + deltaSec);
      }
      const eta = document.querySelector(`[data-t2i-eta="${CSS.escape(t.id)}"]`);
      if (eta) eta.textContent = formatEtaText(t, deltaSec);
    }
  }

  function ensurePolling() {
    if (!pollTimer) pollTimer = setInterval(loadTasks, 1000);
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
  document.addEventListener("srvor:tab", e => { if (e.detail === "t2i") { renderBanner(); loadTasks(); } });
})();
