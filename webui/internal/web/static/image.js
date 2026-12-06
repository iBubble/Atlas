(() => {
  const { $, esc, toast, formatDuration, apiFetch, openLightbox, triggerNpu5Switch, refreshNpu5Status, refreshStatus, mountLoraPicker, formatLoraChip, state } = window.SRVOR;
  const SIZE_PRESETS = [
    ["1024x1024", "1K 方形 (1024×1024 · 1:1)"],
    ["1344x768", "1K 横屏 (1344×768 · 16:9)"],
    ["768x1344", "1K 竖屏 (768×1344 · 9:16)"],
    ["2048x2048", "2K 方形 (2048×2048 · 1:1)"],
    ["2560x1440", "2K 横屏 (2560×1440 · 16:9)"],
    ["1440x2560", "2K 竖屏 (1440×2560 · 9:16)"],
    ["3840x2160", "4K 横屏 (3840×2160 · 16:9)"],
    ["2160x3840", "4K 竖屏 (2160×3840 · 9:16)"],
    ["4096x4096", "4K 超清方形 (4096×4096 · 1:1)"],
  ];
  let refFiles = [];
  let pollTimer = null;
  let tickTimer = null;
  let switchPollTimer = null;
  let switchClockTimer = null;
  let switchStartedAt = 0;
  let lastTasks = [];
  let lastSyncAt = 0;
  let origPromptBackup = "";
  let lastPreviewExpanded = "";
  let loraPicker = null;
  const cardSigs = new Map();
  let pendingAutoLoad4K = new URLSearchParams(window.location.search).get("auto_load_4k") === "1";
  if (pendingAutoLoad4K) {
    window.history.replaceState(null, "", `${window.location.pathname}${window.location.hash}`);
  }

  function renderPane() {
    const pane = $("#tab-image");
    if (!pane) return;
    pane.innerHTML = `
      <div class="page-shell">
        <div id="img-npu5-bar" class="mode-banner is-standby"></div>
        <div class="grid-2">
          <form id="img-form" class="card stack scroll-y">
            <h3 style="margin:0">4K 文生图 & 多图参考编辑</h3>
            <div style="font-size:12px;color:var(--text-muted)">对接按需 4K 引擎 MiniMax-H3-Image (:29106)。不上传参考图走文生图；上传 1~16 张参考图自动切换多图编辑（可在描述中引用 &lt;Picture 1&gt;, &lt;Picture 2&gt;...）。</div>
          <div>
            <label>画面描述词 (Prompt)</label>
            <textarea id="img-prompt" rows="4" placeholder="例如：画一个程序员在深夜办公室专注写代码的写实照片，桌面有双屏显示器和暖光台灯..." required></textarea>
            <div class="prompt-expand-bar">
              <label class="prompt-expand-toggle"><input id="img-auto-expand" type="checkbox" checked /><span>✨ 自动用 Qwen3.8 扩写为专业英文描述（推荐）</span></label>
              <div class="prompt-expand-actions">
                <button type="button" class="btn btn-sm" id="img-expand-btn">✨ 一键扩写预览</button>
                <button type="button" class="btn btn-sm hidden" id="img-restore-btn">恢复原文</button>
              </div>
            </div>
            <div class="prompt-expand-tip">MiniMax-H3-Image 官方建议详细英文描述，开启自动扩写可大幅提升构图与人物结构准确率；Seed 留空时后端自动生成随机种子。</div>
          </div>
          <div class="field-grid">
            <div><label>分辨率 / 比例</label><select id="img-size">${SIZE_PRESETS.map(([v, l]) => `<option value="${v}">${l}</option>`).join("")}</select></div>
            <div><label>输出格式</label><select id="img-format"><option value="png">PNG (无损)</option><option value="jpeg">JPEG</option><option value="webp">WebP</option></select></div>
          </div>
          <div class="field-grid">
            <div><label>随机种子 Seed（留空随机）</label><input id="img-seed" type="number" placeholder="例如 42" /></div>
            <div><label>步数（留空用模型默认 PDD 步数）</label><input id="img-steps" type="number" min="1" max="100" placeholder="默认自动（推荐留空）" /></div>
          </div>
          <div>
            <label>多图参考编辑（可选，最多 16 张）</label>
            <input id="img-refs" type="file" accept="image/png,image/jpeg,image/webp,image/gif" multiple />
            <div id="img-ref-thumbs" class="thumb-list" style="margin-top:8px"></div>
          </div>
          <div id="img-lora-mount"></div>
          <button type="submit" class="btn btn-primary btn-full" id="img-submit-btn">提交图像生成任务</button>
        </form>
        <div class="card stack scroll-y">
          <div class="row" style="justify-content:space-between">
            <h3 style="margin:0">实时任务与结果预览</h3>
            <div class="row" style="gap:6px">
              <button type="button" id="img-clear-btn" class="btn btn-sm">清空已结束</button>
              <button type="button" id="img-refresh-btn" class="btn btn-sm">刷新队列</button>
            </div>
          </div>
          <div id="img-task-list" class="stack"></div>
        </div>
      </div>
      </div>`;
    $("#img-refs").addEventListener("change", onSelectRefs);
    $("#img-form").addEventListener("submit", submitImageTask);
    $("#img-refresh-btn").addEventListener("click", loadTasks);
    $("#img-clear-btn").addEventListener("click", clearFinishedTasks);
    $("#img-expand-btn").addEventListener("click", previewExpandPrompt);
    $("#img-restore-btn").addEventListener("click", () => {
      if (origPromptBackup) $("#img-prompt").value = origPromptBackup;
      lastPreviewExpanded = "";
      $("#img-restore-btn").classList.add("hidden");
    });
    loraPicker = mountLoraPicker({
      container: "#img-lora-mount",
      target: "image",
      promptEl: "#img-prompt",
      stepsEl: "#img-steps",
    });
    renderNpu5Bar();
  }

  function renderNpu5Bar() {
    const bar = $("#img-npu5-bar");
    if (!bar) return;
    const svc = state.services.image || {};
    const n5 = state.npu5 || {};
    const submitBtn = $("#img-submit-btn");

    if (n5.switching) {
      if (!switchStartedAt) switchStartedAt = Date.now();
      const elapsed = Math.max(0, Math.floor((Date.now() - switchStartedAt) / 1000));
      const targetText = n5.target_mode === "h3-image-4k" ? "正在按需加载 MiniMax-H3-Image（约 2.8 分钟）" : "正在释放 4K 显存/内存并恢复常驻引擎";
      bar.className = "mode-banner is-switching";
      bar.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-switching"><span class="status-led deploying"></span>NPU 5 按需切换中</span>
          <div>
            <div class="mode-banner-title">${esc(n5.stage_label || targetText)}</div>
            <div class="mode-banner-sub">${targetText} · 已耗时 <strong id="img-switch-elapsed">${formatSec(elapsed)}</strong>（加载完成自动解锁生图）</div>
          </div>
        </div>
        <div class="mode-banner-actions"><button type="button" class="btn btn-sm" id="img-npu5-refresh">立即刷新</button></div>`;
      if (submitBtn) { submitBtn.disabled = true; submitBtn.textContent = "4K 引擎按需切换加载中…"; }
      ensureSwitchPolling();
    } else if (svc.online) {
      switchStartedAt = 0;
      stopSwitchPolling();
      bar.className = "mode-banner is-online";
      bar.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-online"><span class="status-led online"></span>4K 引擎运行中</span>
          <div>
            <div class="mode-banner-title">MiniMax-H3-Image (:29106) 已就绪 · ${svc.latency_ms ?? 0}ms</div>
            <div class="mode-banner-sub">支持原生 4K 超清文生图与 16 图参考精绘；使用完毕建议释放显存/内存切回常驻极速文生图</div>
          </div>
        </div>
        <div class="mode-banner-actions">
          <button type="button" class="btn btn-sm btn-warn" id="img-release-4k-btn">♻️ 释放 4K 显存/内存并恢复常驻（Z-Image-Turbo + Qwen-Image-Edit）</button>
        </div>`;
      if (submitBtn) { submitBtn.disabled = false; submitBtn.textContent = "提交图像生成任务"; }
    } else {
      switchStartedAt = 0;
      stopSwitchPolling();
      const errNote = n5.last_error ? ` · 上次切换异常：${n5.last_error}` : "";
      bar.className = "mode-banner is-standby";
      bar.innerHTML = `<div class="mode-banner-info">
          <span class="mode-pill is-standby"><span class="status-led standby"></span>按需待命</span>
          <div>
            <div class="mode-banner-title">按需待命（当前零显存/零内存占用）</div>
            <div class="mode-banner-sub">NPU 5 当前运行常驻极速模式；点击右侧按钮可按需拉起 4K 引擎${esc(errNote)}</div>
          </div>
        </div>
        <div class="mode-banner-actions">
          <button type="button" class="btn btn-sm btn-primary" id="img-load-4k-btn">🚀 按需加载 MiniMax-H3-Image（约 2.8 分钟）</button>
        </div>`;
      if (submitBtn) { submitBtn.disabled = true; submitBtn.textContent = "请先点击上方按钮按需加载 4K 引擎"; }
    }

    $("#img-npu5-refresh", bar)?.addEventListener("click", () => { refreshNpu5Status(); refreshStatus(); });
    $("#img-load-4k-btn", bar)?.addEventListener("click", () => startSwitchMode("h3-image-4k", true));
    $("#img-release-4k-btn", bar)?.addEventListener("click", () => startSwitchMode("dual-resident", true));
  }

  async function startSwitchMode(mode, needConfirm) {
    if (needConfirm) {
      const msg = mode === "h3-image-4k"
        ? "确认按需加载 4K MiniMax-H3-Image？将暂停常驻文生图/图生图并释放 NPU 5，冷启动加载约 2.8 分钟。"
        : "确认释放 4K MiniMax-H3-Image（释放 ~100GB 主机内存与 NPU 5 显存）并恢复常驻 Z-Image-Turbo + Qwen-Image-Edit？";
      if (!confirm(msg)) return;
    }
    try {
      switchStartedAt = Date.now();
      await triggerNpu5Switch(mode);
      toast(mode === "h3-image-4k" ? "已开始按需加载 MiniMax-H3-Image，请稍候约 2.8 分钟…" : "已开始释放 4K 显存并恢复常驻模式…", "ok");
      renderNpu5Bar();
      ensureSwitchPolling();
    } catch (err) {
      switchStartedAt = 0;
      toast(err.message, "err");
      renderNpu5Bar();
    }
  }

  function ensureSwitchPolling() {
    if (!switchPollTimer) {
      switchPollTimer = setInterval(async () => {
        const n5 = await refreshNpu5Status();
        if (n5 && !n5.switching) {
          stopSwitchPolling();
          await refreshStatus();
          renderNpu5Bar();
          if (n5.last_error) toast("NPU 5 模式切换失败：" + n5.last_error, "err");
          else toast(n5.active_mode === "h3-image-4k" ? "MiniMax-H3-Image 4K 引擎已就绪，已解锁生图！" : "已恢复常驻极速文生图模式！", "ok");
        }
      }, 2500);
    }
    if (!switchClockTimer) {
      switchClockTimer = setInterval(() => {
        const el = $("#img-switch-elapsed");
        if (el && switchStartedAt) el.textContent = formatSec(Math.floor((Date.now() - switchStartedAt) / 1000));
      }, 1000);
    }
  }

  function stopSwitchPolling() {
    if (switchPollTimer) { clearInterval(switchPollTimer); switchPollTimer = null; }
    if (switchClockTimer) { clearInterval(switchClockTimer); switchClockTimer = null; }
  }

  async function previewExpandPrompt() {
    const ta = $("#img-prompt");
    const raw = ta.value.trim();
    if (!raw) { toast("请先输入画面描述词", "err"); return; }
    const btn = $("#img-expand-btn");
    btn.disabled = true;
    btn.textContent = "扩写中…";
    try {
      const resp = await apiFetch("/api/prompt/expand", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prompt: raw, mode: refFiles.length > 0 ? "image_edit" : "image_t2i", ref_count: refFiles.length }),
      });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      origPromptBackup = raw;
      lastPreviewExpanded = data.expanded_prompt || "";
      ta.value = lastPreviewExpanded;
      $("#img-restore-btn").classList.remove("hidden");
      toast(`Qwen3.8 扩写完成 (${((data.elapsed_ms || 0) / 1000).toFixed(1)}s)，已填入输入框可直接微调`, "ok");
    } catch (err) { toast("提示词扩写失败：" + err.message, "err"); }
    finally { btn.disabled = false; btn.textContent = "✨ 一键扩写预览"; }
  }

  function isJpegMultiFrame(bytes) {
    if (bytes.length < 4 || bytes[0] !== 0xff || bytes[1] !== 0xd8) return false;
    let pos = 2;
    while (pos + 1 < bytes.length) {
      if (bytes[pos] !== 0xff) { pos++; continue; }
      while (pos < bytes.length && bytes[pos] === 0xff) pos++;
      if (pos >= bytes.length) break;
      const marker = bytes[pos++];
      if (marker === 0x00 || marker === 0x01 || (marker >= 0xd0 && marker <= 0xd7) || marker === 0xd8) continue;
      if (marker === 0xd9) return hasSecondJpegSOI(bytes, pos);
      if (pos + 2 > bytes.length) break;
      const segLen = (bytes[pos] << 8) | bytes[pos + 1];
      if (segLen < 2 || pos + segLen > bytes.length) break;
      if (marker === 0xe2 && segLen >= 6 &&
          bytes[pos + 2] === 0x4d && bytes[pos + 3] === 0x50 && bytes[pos + 4] === 0x46 && bytes[pos + 5] === 0x00) {
        return true;
      }
      pos += segLen;
      if (marker === 0xda) {
        while (pos + 1 < bytes.length) {
          if (bytes[pos] === 0xff && bytes[pos + 1] === 0xd9) return hasSecondJpegSOI(bytes, pos + 2);
          pos++;
        }
        break;
      }
    }
    return false;
  }

  function hasSecondJpegSOI(bytes, start) {
    for (let i = start; i + 2 < bytes.length; i++) {
      if (bytes[i] === 0xff && bytes[i + 1] === 0xd8 && bytes[i + 2] === 0xff) return true;
    }
    return false;
  }

  function isPngAnimated(bytes) {
    if (bytes.length < 8 || bytes[0] !== 0x89 || bytes[1] !== 0x50 || bytes[2] !== 0x4e || bytes[3] !== 0x47) return false;
    let pos = 8;
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    while (pos + 12 <= bytes.length) {
      const len = view.getUint32(pos, false);
      const tag = String.fromCharCode(bytes[pos + 4], bytes[pos + 5], bytes[pos + 6], bytes[pos + 7]);
      if (tag === "acTL") return true;
      if (tag === "IDAT" || tag === "IEND") return false;
      pos += 12 + len;
    }
    return false;
  }

  function isWebpAnimated(bytes) {
    if (bytes.length < 12 || String.fromCharCode(...bytes.slice(0, 4)) !== "RIFF" || String.fromCharCode(...bytes.slice(8, 12)) !== "WEBP") return false;
    let pos = 12;
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
    while (pos + 8 <= bytes.length) {
      const id = String.fromCharCode(bytes[pos], bytes[pos + 1], bytes[pos + 2], bytes[pos + 3]);
      const sz = view.getUint32(pos + 4, true);
      if (id === "VP8X" && pos + 9 <= bytes.length && (bytes[pos + 8] & 0x02) !== 0) return true;
      if (id === "ANIM" || id === "ANMF") return true;
      pos += 8 + sz + (sz & 1);
    }
    return false;
  }

  async function needsStaticFlatten(file) {
    const sliceLimit = Math.min(file.size, 32 * 1024 * 1024);
    const bytes = new Uint8Array(await file.slice(0, sliceLimit).arrayBuffer());
    if (bytes.length >= 6) {
      const hdr = String.fromCharCode(...bytes.slice(0, 6));
      if (hdr === "GIF87a" || hdr === "GIF89a") return { flatten: true, isJpeg: false };
    }
    if (bytes.length >= 2 && bytes[0] === 0xff && bytes[1] === 0xd8) {
      return { flatten: isJpegMultiFrame(bytes), isJpeg: true };
    }
    if (bytes.length >= 8 && bytes[0] === 0x89 && bytes[1] === 0x50) {
      return { flatten: isPngAnimated(bytes), isJpeg: false };
    }
    if (bytes.length >= 12 && String.fromCharCode(...bytes.slice(0, 4)) === "RIFF" && String.fromCharCode(...bytes.slice(8, 12)) === "WEBP") {
      return { flatten: isWebpAnimated(bytes), isJpeg: false };
    }
    return { flatten: false, isJpeg: false };
  }

  async function flattenToStaticImageFile(file) {
    try {
      const { flatten, isJpeg } = await needsStaticFlatten(file);
      if (!flatten) return { file, flattened: false };
      const bitmap = await createImageBitmap(file);
      const canvas = document.createElement("canvas");
      canvas.width = bitmap.width;
      canvas.height = bitmap.height;
      const ctx = canvas.getContext("2d");
      if (!ctx) { bitmap.close(); return { file, flattened: false }; }
      ctx.drawImage(bitmap, 0, 0);
      bitmap.close();
      const targetMime = isJpeg ? "image/jpeg" : "image/png";
      let blob = await new Promise(resolve => canvas.toBlob(resolve, targetMime, 0.95));
      let ext = isJpeg ? ".jpg" : ".png";
      let outMime = targetMime;
      if (blob && !isJpeg && blob.size > 16 * 1024 * 1024) {
        const jpgBlob = await new Promise(resolve => canvas.toBlob(resolve, "image/jpeg", 0.95));
        if (jpgBlob) { blob = jpgBlob; ext = ".jpg"; outMime = "image/jpeg"; }
      }
      if (!blob) return { file, flattened: false };
      const base = (file.name || "reference").replace(/\.[^.]+$/, "");
      return { file: new File([blob], `${base}${ext}`, { type: outMime }), flattened: true };
    } catch (_) {
      return { file, flattened: false };
    }
  }

  async function onSelectRefs(e) {
    const picked = Array.from(e.target.files || []);
    e.target.value = "";
    let flattenedAny = false;
    for (const f of picked) {
      if (refFiles.length >= 16) { toast("最多上传 16 张参考图", "err"); break; }
      const { file: readyFile, flattened } = await flattenToStaticImageFile(f);
      if (flattened) flattenedAny = true;
      refFiles.push({ file: readyFile, preview: URL.createObjectURL(readyFile) });
    }
    if (flattenedAny) toast("已自动提取参考图静态首帧（兼容 HDR/多帧图与动图）", "ok");
    renderRefThumbs();
  }

  function renderRefThumbs() {
    $("#img-ref-thumbs").innerHTML = refFiles.map((r, i) => `
      <div class="thumb-chip" title="Picture ${i + 1}: ${esc(r.file.name)}"><img src="${r.preview}" /><button type="button" data-idx="${i}">×</button></div>`).join("");
    $("#img-ref-thumbs").querySelectorAll("button").forEach(b => b.addEventListener("click", () => {
      const [removed] = refFiles.splice(Number(b.dataset.idx), 1);
      if (removed) URL.revokeObjectURL(removed.preview);
      renderRefThumbs();
    }));
  }

  async function submitImageTask(e) {
    e.preventDefault();
    const prompt = $("#img-prompt").value.trim();
    if (!prompt) return;
    const fd = new FormData();
    fd.append("prompt", prompt);
    fd.append("size", $("#img-size").value);
    fd.append("output_format", $("#img-format").value);
    const shouldAutoExpand = $("#img-auto-expand").checked && prompt !== lastPreviewExpanded;
    fd.append("auto_expand", shouldAutoExpand ? "true" : "false");
    if ($("#img-seed").value.trim()) fd.append("seed", $("#img-seed").value.trim());
    if ($("#img-steps").value.trim()) fd.append("num_inference_steps", $("#img-steps").value.trim());
    const loraSel = loraPicker ? loraPicker.getSelection() : { lora_id: "", lora_scale: null };
    if (loraSel.lora_id) {
      fd.append("lora_id", loraSel.lora_id);
      if (Number.isFinite(loraSel.lora_scale)) fd.append("lora_scale", String(loraSel.lora_scale));
    }
    refFiles.forEach(r => fd.append("images", r.file, r.file.name));

    $("#img-submit-btn").disabled = true;
    try {
      const resp = await apiFetch("/api/images/tasks", { method: "POST", body: fd });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast("图像任务已提交，正在后台异步执行", "ok");
      await loadTasks();
      ensurePolling();
    } catch (err) { toast(err.message, "err"); }
    finally { renderNpu5Bar(); }
  }

  async function loadTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=image");
      if (!resp.ok) return;
      const { tasks = [] } = await resp.json();
      lastTasks = tasks;
      lastSyncAt = Date.now();
      renderTasks(tasks);
      if (tasks.some(t => t.status === "queued" || t.status === "running")) ensurePolling();
      else stopPolling();
    } catch (_) {}
  }

  function formatSec(sec) {
    const s = Math.max(0, Math.floor(sec || 0));
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    if (h > 0) return `${h}小时${m}分${r}秒`;
    return m > 0 ? `${m}分${r}秒` : `${r}秒`;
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
    const stLabel = { queued: "排队中", running: "生成中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 0)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 5) : pct);
    const stageLabel = t.stage_label || stLabel;
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
    const chips = [];
    if (t.status === "queued" && t.queue_position > 0) chips.push(`<span class="task-meta-chip">排队位次 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    if (t.total_steps > 0) {
      chips.push(t.status === "succeeded"
        ? `<span class="task-meta-chip">步数 <strong>共 ${t.total_steps} 步</strong></span>`
        : `<span class="task-meta-chip">步数 <strong>第 ${t.step || 0} / ${t.total_steps} 步</strong></span>`);
    }
    if (t.step_rate) chips.push(`<span class="task-meta-chip">速率 <strong>${esc(t.step_rate)}</strong></span>`);
    const loraChip = formatLoraChip(t.params);
    if (loraChip) chips.push(loraChip);
    const seedTag = t.params?.seed ? ` · seed ${esc(t.params.seed)}` : "";
    const expandedPrompt = t.params?.expanded_prompt || "";
    const expandNote = t.params?.expand_note || "";

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>${esc(t.params?.mode || "t2i")} · ${esc(t.params?.size || "")}${seedTag}</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-elapsed-id="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-eta-id="${esc(t.id)}">${formatEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm img-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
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
      ${expandedPrompt ? `<details class="task-expanded-box"><summary>✨ 查看实际送入模型的英文描述（Qwen3.8 扩写）</summary><div class="task-expanded-text">${esc(expandedPrompt)}</div></details>` : ""}
      ${expandNote ? `<div class="task-expand-warn">${esc(expandNote)}</div>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div><img src="${esc(item.url)}" style="max-width:100%;max-height:360px;border-radius:8px;cursor:pointer" class="img-zoom" />
        <div class="row" style="margin-top:8px;flex-wrap:wrap"><a class="btn btn-sm btn-primary" href="${esc(item.url)}" download="${esc(item.filename)}">下载原图</a>
        <button type="button" class="btn btn-sm img-del" data-id="${esc(t.id)}">删除记录</button>
        <button type="button" class="btn btn-danger btn-sm img-del-file" data-id="${esc(t.id)}">删除含文件</button>
        <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)}${t.total_steps > 0 ? ` · ${t.total_steps} 步` : ""}${t.step_rate ? ` · ${esc(t.step_rate)}` : ""}</span></div></div>`
      : (!isActive ? `<div class="row" style="margin-top:6px"><button type="button" class="btn btn-sm img-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  function renderTasks(tasks) {
    const box = $("#img-task-list");
    if (!tasks.length) {
      cardSigs.clear();
      box.innerHTML = `<div style="color:var(--text-muted)">暂无图像任务，提交后将在此实时显示阶段进度、步数速率与高清成图，并自动归档至作品画廊。</div>`;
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
      if (!card) {
        card = document.createElement("div");
        card.dataset.taskId = t.id;
      }
      if (cardSigs.get(t.id) !== sig) {
        card.className = `task-card task-status-${t.status}`;
        card.innerHTML = buildTaskCardHTML(t);
        card.querySelectorAll(".img-zoom").forEach(img => img.addEventListener("click", () => openLightbox(`<img src="${img.src}" />`)));
        card.querySelectorAll(".img-cancel").forEach(b => b.addEventListener("click", async () => {
          await apiFetch(`/api/tasks/${b.dataset.id}`, { method: "DELETE" }); toast("已请求取消任务"); loadTasks();
        }));
        card.querySelectorAll(".img-del").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, false)));
        card.querySelectorAll(".img-del-file").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, true)));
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
      const resp = await apiFetch("/api/tasks?kind=image", { method: "DELETE" });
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
  document.addEventListener("srvor:ready", async () => {
    renderNpu5Bar();
    loadTasks();
    if (pendingAutoLoad4K) {
      pendingAutoLoad4K = false;
      await Promise.all([refreshStatus(), refreshNpu5Status()]);
      const svc = state.services.image || {};
      const n5 = state.npu5 || {};
      if (!svc.online && !n5.switching) startSwitchMode("h3-image-4k", false);
    }
  });
  document.addEventListener("srvor:status", renderNpu5Bar);
  document.addEventListener("srvor:npu5", renderNpu5Bar);
  document.addEventListener("srvor:tab", e => { if (e.detail === "image") { refreshNpu5Status(); renderNpu5Bar(); loadTasks(); } });
  document.addEventListener("srvor:tab-action", e => {
    if (e.detail?.tab === "image" && e.detail?.autoLoad4K) {
      const svc = state.services.image || {};
      const n5 = state.npu5 || {};
      if (!svc.online && !n5.switching) startSwitchMode("h3-image-4k", false);
    }
  });
})();
