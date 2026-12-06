(() => {
  const { $, esc, toast, formatDuration, apiFetch, mountLoraPicker, formatLoraChip, state } = window.SRVOR;
  let refFiles = [];
  let pollTimer = null;
  let tickTimer = null;
  let lastTasks = [];
  let lastSyncAt = 0;
  let origPromptBackup = "";
  let lastPreviewExpanded = "";
  let loraPicker = null;
  const cardSigs = new Map();
  const etaCeilingByTask = new Map();
  const etaStatusByTask = new Map();

  function renderPane() {
    const pane = $("#tab-video");
    if (!pane) return;
    pane.innerHTML = `
      <div class="grid-2">
        <form id="vid-form" class="card stack scroll-y">
          <h3 style="margin:0">MiniMax-H3 音视频生成</h3>
          <div style="font-size:12px;color:var(--text-muted)">对接 MiniMax-H3 (:29102) <code>/v1/videos</code> 原生异步任务接口，后端串行队列 + 无超时限制防断连，支持带声 MP4 原生播放。</div>
          <div><label>任务模式</label>
            <select id="vid-task">
              <option value="t2va">T2VA · 文生音视频（无需参考图）</option>
              <option value="fl2va">FL2VA · 首帧 / 首尾帧图生音视频（1或2张图）</option>
              <option value="ref2va">Ref2VA · 参考图主体一致音视频（1张或多张图）</option>
            </select>
          </div>
          <div>
            <label>音视频描述词 (Prompt，可描述画面与声音)</label>
            <textarea id="vid-prompt" rows="3" placeholder="例如：海浪拍打礁石的日落海岸，海风呼啸与海鸥鸣叫，电影级镜头缓慢推进..." required></textarea>
            <div class="prompt-expand-bar">
              <label class="prompt-expand-toggle"><input id="vid-auto-expand" type="checkbox" /><span>✨ 自动用 Qwen3.8 扩写为专业英文描述（推荐）</span></label>
              <div class="prompt-expand-actions">
                <button type="button" class="btn btn-sm" id="vid-expand-btn">✨ 一键扩写预览</button>
                <button type="button" class="btn btn-sm hidden" id="vid-restore-btn">恢复原文</button>
              </div>
            </div>
            <div class="prompt-expand-tip">MiniMax-H3 官方建议详细英文画面与声效描述，开启自动扩写可显著提升镜头运动与声音同步质量；Seed 留空自动随机。</div>
          </div>
          <div id="vid-ref-wrap" class="hidden">
            <label id="vid-ref-label">参考图上传</label>
            <input id="vid-refs" type="file" accept="image/png,image/jpeg,image/webp" multiple />
            <div id="vid-ref-thumbs" class="thumb-list" style="margin-top:8px"></div>
          </div>
          <div class="field-grid">
            <div><label>Turbo LoRA 加速</label>
              <select id="vid-turbo">
                <option value="none">关闭（标准高质量 21 步）</option>
                <option value="fl2v_4step">FL2V Turbo 4步（steps=5, shift=6）</option>
                <option value="ref2v_8step">Ref2V Turbo 8步（steps=9, shift=6）</option>
              </select>
            </div>
            <div><label>采样器 (sampler_mode)</label>
              <select id="vid-sampler"><option value="res_multistep">res_multistep（二阶推荐）</option><option value="euler">euler（一阶原生）</option></select>
            </div>
          </div>
          <div id="vid-lora-mount"></div>
          <div class="field-grid">
            <div><label>画幅比例</label><select id="vid-ratio"><option value="16:9">16:9 (1344×768)</option><option value="9:16">9:16 (768×1344)</option><option value="1:1">1:1 (768×768)</option><option value="adaptive">adaptive (自适应参考图)</option></select></div>
            <div><label>时长 (4–15秒) / 帧率 (固定24)</label><div class="row"><input id="vid-duration" type="number" step="0.5" min="4" max="15" value="5.0" title="MiniMax-H3 输出时长需在 4–15 秒之间" style="width:48%" /><input id="vid-fps" type="number" value="24" readonly disabled title="MiniMax-H3 模型原生输出帧率固定为 24 fps，不可更改" style="width:48%;opacity:0.75;cursor:not-allowed" /></div></div>
          </div>
          <div class="field-grid">
            <div><label>去噪步数 / Flow Shift</label><div class="row"><input id="vid-steps" type="number" min="1" max="100" value="21" style="width:48%" /><input id="vid-shift" type="number" step="0.5" value="12" style="width:48%" /></div></div>
            <div><label>随机种子 Seed（选填）</label><input id="vid-seed" type="number" placeholder="留空随机" /></div>
          </div>
          <div class="subtitle-opt-box">
            <div class="subtitle-opt-head">
              <label class="prompt-expand-toggle"><input id="vid-anti-liquify" type="checkbox" /><span>🛡️ 开启防液化高画质优化（默认不勾选 · 极速 2–3 分钟）</span></label>
            </div>
            <div class="prompt-expand-tip" style="margin-top:4px">默认不勾选时采用极速稀疏与缓存加速，5–10 秒视频约 2–3 分钟出片；勾选后启用首尾全稠密保护与保守缓存，显著改善人物动作变形/液化，但渲染耗时大幅增加，15 秒满配或 Ref2VA 多参考图可能需要 20–40 分钟，系统支持无超时异步等待。</div>
          </div>
          <div class="subtitle-opt-box">
            <div class="subtitle-opt-head">
              <label class="prompt-expand-toggle"><input id="vid-lip-sync" type="checkbox" /><span>👄 开启 AI 对口型（人声唇形同步 · CPU 异步处理）</span></label>
            </div>
            <div class="prompt-expand-tip" style="margin-top:4px">勾选后，若开启 AI 扩写将引导主体正面/微侧中近景出镜；出片后先在 CPU 分离人声干声并逐帧对齐人物口型（于硬字幕烧录前执行），无清晰正脸或无人声时无损保留原片。</div>
          </div>
          <div class="subtitle-opt-box">
            <div class="subtitle-opt-head">
              <label class="prompt-expand-toggle"><input id="vid-subtitle-enabled" type="checkbox" /><span>🎬 自动生成同步硬字幕（CPU 异步烧录）</span></label>
              <div id="vid-subtitle-langs" class="subtitle-lang-group is-disabled">
                <label class="subtitle-lang-chip"><input id="vid-subtitle-zh" type="checkbox" checked disabled /><span>中文</span></label>
                <label class="subtitle-lang-chip"><input id="vid-subtitle-en" type="checkbox" disabled /><span>英文</span></label>
              </div>
            </div>
            <div class="prompt-expand-tip" style="margin-top:4px">视频渲染完成后自动在 CPU 上执行语音识别、Qwen3.8 校对/翻译并压制硬字幕到 MP4；同时勾选中文与英文将上下同步双语显示。</div>
          </div>
          <details style="font-size:12px"><summary style="cursor:pointer;color:var(--text-muted)">高级路径与音频参考（选填）</summary>
            <div class="stack" style="margin-top:8px">
              <div><label>自定义 Turbo LoRA 容器内路径</label><input id="vid-lora-path" type="text" placeholder="默认自动使用服务端配置路径" /></div>
              <div><label>参考音频 URL（仅 Ref2VA 选填）</label><input id="vid-audio-url" type="text" placeholder="http://127.0.0.1:18080/audio.mp3" /></div>
            </div>
          </details>
          <button type="submit" class="btn btn-primary btn-full" id="vid-submit-btn">提交音视频生成任务</button>
        </form>
        <div class="card stack scroll-y">
          <div class="row" style="justify-content:space-between">
            <h3 style="margin:0">异步任务队列 & 播放预览</h3>
            <div class="row" style="gap:6px">
              <button type="button" id="vid-clear-btn" class="btn btn-sm">清空已结束</button>
              <button type="button" id="vid-refresh-btn" class="btn btn-sm">刷新队列</button>
            </div>
          </div>
          <div id="vid-task-list" class="stack"></div>
        </div>
      </div>`;
    bindEvents();
  }

  function bindEvents() {
    $("#vid-task").addEventListener("change", syncModeUI);
    $("#vid-turbo").addEventListener("change", syncTurboPreset);
    $("#vid-refs").addEventListener("change", onSelectRefs);
    $("#vid-subtitle-enabled").addEventListener("change", syncSubtitleUI);
    $("#vid-form").addEventListener("submit", submitVideoTask);
    $("#vid-refresh-btn").addEventListener("click", loadTasks);
    $("#vid-clear-btn").addEventListener("click", clearFinishedTasks);
    $("#vid-expand-btn").addEventListener("click", previewExpandPrompt);
    $("#vid-restore-btn").addEventListener("click", () => {
      if (origPromptBackup) $("#vid-prompt").value = origPromptBackup;
      lastPreviewExpanded = "";
      $("#vid-restore-btn").classList.add("hidden");
    });
    loraPicker = mountLoraPicker({
      container: "#vid-lora-mount",
      target: "video",
      promptEl: "#vid-prompt",
      stepsEl: "#vid-steps",
      includeKinds: ["peft"],
      taskFilter: $("#vid-task").value,
      onChange: sel => {
        if (!sel?.lora_id) return;
        const turboEl = $("#vid-turbo");
        if (turboEl && turboEl.value !== "none") {
          turboEl.value = "none";
          $("#vid-steps").value = 21;
          $("#vid-shift").value = 12;
          $("#vid-steps").dispatchEvent(new Event("change"));
          toast("单次生成仅支持 1 个 LoRA，已自动关闭 Turbo 加速", "info");
        }
      },
    });
    syncModeUI();
    syncSubtitleUI();
  }

  function syncSubtitleUI() {
    const enabled = $("#vid-subtitle-enabled").checked;
    const zhEl = $("#vid-subtitle-zh");
    const enEl = $("#vid-subtitle-en");
    const grp = $("#vid-subtitle-langs");
    if (enabled && !zhEl.checked && !enEl.checked) zhEl.checked = true;
    zhEl.disabled = !enabled;
    enEl.disabled = !enabled;
    grp.classList.toggle("is-disabled", !enabled);
  }

  async function previewExpandPrompt() {
    const ta = $("#vid-prompt");
    const raw = ta.value.trim();
    if (!raw) { toast("请先输入音视频描述词", "err"); return; }
    const btn = $("#vid-expand-btn");
    btn.disabled = true;
    btn.textContent = "扩写中…";
    try {
      const resp = await apiFetch("/api/prompt/expand", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ prompt: raw, mode: "video", ref_count: refFiles.length }),
      });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      origPromptBackup = raw;
      lastPreviewExpanded = data.expanded_prompt || "";
      ta.value = lastPreviewExpanded;
      $("#vid-restore-btn").classList.remove("hidden");
      toast(`Qwen3.8 扩写完成 (${((data.elapsed_ms || 0) / 1000).toFixed(1)}s)，已填入输入框可直接微调`, "ok");
    } catch (err) { toast("提示词扩写失败：" + err.message, "err"); }
    finally { btn.disabled = false; btn.textContent = "✨ 一键扩写预览"; }
  }

  function syncModeUI() {
    const task = $("#vid-task").value;
    $("#vid-ref-wrap").classList.toggle("hidden", task === "t2va");
    $("#vid-refs").accept = task === "ref2va"
      ? "image/png,image/jpeg,image/webp,video/mp4,video/quicktime,.mp4,.mov"
      : "image/png,image/jpeg,image/webp";
    $("#vid-ref-label").textContent = task === "fl2va"
      ? "上传 1 张首帧图，或 2 张图（第1张首帧 + 第2张尾帧）"
      : "上传参考图或参考视频（最多 9 张图 / 3 段 MP4/MOV 视频）";
    if (task === "ref2va") $("#vid-ratio").value = "adaptive";
    if (loraPicker) {
      const prevId = loraPicker.getSelection().lora_id;
      loraPicker.setTaskFilter(task);
      if (prevId && !loraPicker.getSelection().lora_id) {
        toast("当前任务模式不适用此前所选 LoRA，已自动取消选择", "info");
      }
    }
  }

  function syncTurboPreset() {
    const turbo = $("#vid-turbo").value;
    if (turbo === "fl2v_4step") {
      $("#vid-steps").value = 5; $("#vid-shift").value = 6;
      $("#vid-lora-path").placeholder = state.defaults.turbo_fl2v_path || "/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors";
      if (loraPicker?.getSelection().lora_id) {
        loraPicker.clear({ silent: true });
        toast("单次生成仅支持 1 个 LoRA，已自动取消社区增强 LoRA", "info");
      }
    } else if (turbo === "ref2v_8step") {
      $("#vid-steps").value = 9; $("#vid-shift").value = 6;
      $("#vid-lora-path").placeholder = state.defaults.turbo_ref2v_path || "/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_ref2v_turbo_8step_v1.0_768p_bf16.safetensors";
      if (loraPicker?.getSelection().lora_id) {
        loraPicker.clear({ silent: true });
        toast("单次生成仅支持 1 个 LoRA，已自动取消社区增强 LoRA", "info");
      }
    } else {
      $("#vid-steps").value = 21; $("#vid-shift").value = 12;
    }
  }

  function onSelectRefs(e) {
    for (const f of Array.from(e.target.files || [])) refFiles.push({ file: f, preview: URL.createObjectURL(f) });
    e.target.value = "";
    $("#vid-ref-thumbs").innerHTML = refFiles.map((r, i) => {
      const isVid = (r.file.type || "").startsWith("video/") || /\.(mp4|mov)$/i.test(r.file.name);
      const mediaTag = isVid ? `<video src="${r.preview}" muted style="width:100%;height:100%;object-fit:cover"></video>` : `<img src="${r.preview}" />`;
      return `<div class="thumb-chip" title="#${i + 1} ${esc(r.file.name)}">${mediaTag}<button type="button" data-idx="${i}">×</button></div>`;
    }).join("");
    $("#vid-ref-thumbs").querySelectorAll("button").forEach(b => b.addEventListener("click", () => {
      const [rem] = refFiles.splice(Number(b.dataset.idx), 1);
      if (rem) URL.revokeObjectURL(rem.preview);
      onSelectRefs({ target: { files: [] } });
    }));
  }

  async function submitVideoTask(e) {
    e.preventDefault();
    const fd = new FormData();
    const ratio = $("#vid-ratio").value;
    const dims = { "16:9": [1344, 768], "9:16": [768, 1344], "1:1": [768, 768] }[ratio];
    const prompt = $("#vid-prompt").value.trim();
    fd.append("task", $("#vid-task").value);
    fd.append("prompt", prompt);
    const shouldAutoExpand = $("#vid-auto-expand").checked && prompt !== lastPreviewExpanded;
    fd.append("auto_expand", shouldAutoExpand ? "true" : "false");
    fd.append("turbo_mode", $("#vid-turbo").value);
    fd.append("sampler_mode", $("#vid-sampler").value);
    fd.append("aspect_ratio", ratio);
    if (dims && $("#vid-task").value === "t2va") { fd.append("width", dims[0]); fd.append("height", dims[1]); }
    fd.append("short_edge", "768");
    const durationVal = Number($("#vid-duration").value);
    if (!Number.isFinite(durationVal) || durationVal < 4 || durationVal > 15) {
      toast("MiniMax-H3 视频时长需在 4 至 15 秒之间", "err");
      return;
    }
    fd.append("duration", String(durationVal));
    fd.append("fps", "24");
    fd.append("num_inference_steps", $("#vid-steps").value);
    fd.append("flow_shift", $("#vid-shift").value);
    if ($("#vid-seed").value.trim()) fd.append("seed", $("#vid-seed").value.trim());
    if ($("#vid-lora-path").value.trim()) fd.append("lora_path", $("#vid-lora-path").value.trim());
    const loraSel = loraPicker ? loraPicker.getSelection() : { lora_id: "", lora_scale: null };
    if (loraSel.lora_id) {
      fd.append("lora_id", loraSel.lora_id);
      if (Number.isFinite(loraSel.lora_scale)) fd.append("lora_scale", String(loraSel.lora_scale));
    }
    if ($("#vid-audio-url").value.trim()) fd.append("audio_reference_url", $("#vid-audio-url").value.trim());
    const subEnabled = $("#vid-subtitle-enabled").checked;
    const subZh = $("#vid-subtitle-zh").checked;
    const subEn = $("#vid-subtitle-en").checked;
    if (subEnabled && !subZh && !subEn) {
      toast("请至少勾选一种字幕语言（中文或英文）", "err");
      return;
    }
    fd.append("subtitle_enabled", subEnabled ? "true" : "false");
    fd.append("subtitle_zh", subZh ? "true" : "false");
    fd.append("subtitle_en", subEn ? "true" : "false");
    fd.append("anti_liquify", $("#vid-anti-liquify").checked ? "true" : "false");
    fd.append("lip_sync", $("#vid-lip-sync").checked ? "true" : "false");
    if ($("#vid-task").value !== "t2va") refFiles.forEach(r => fd.append("references", r.file, r.file.name));

    $("#vid-submit-btn").disabled = true;
    try {
      const resp = await apiFetch("/api/videos/tasks", { method: "POST", body: fd });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(`音视频任务已入队 (${data.id})`, "ok");
      await loadTasks();
      ensurePolling();
    } catch (err) { toast(err.message, "err"); }
    finally { $("#vid-submit-btn").disabled = false; }
  }

  async function loadTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=video");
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
      if (t.stage === "subtitling") return "CPU 烧录中";
      return t.stage === "decoding" ? "即将完成" : "当前步计算中…";
    }
    if (t.stage === "subtitling") return "CPU 烧录中";
    return t.stage === "decoding" ? "即将完成" : "估算中";
  }

  function formatSubtitleLangLabel(langs) {
    if (!Array.isArray(langs) || !langs.length) return "";
    const hasZh = langs.includes("zh");
    const hasEn = langs.includes("en");
    if (hasZh && hasEn) return "中英双语";
    return hasZh ? "中文" : "英文";
  }

  function taskSignature(t) {
    return [
      t.status, t.stage, t.stage_label, t.progress, t.step, t.total_steps, t.step_rate, t.eta_seconds,
      t.queue_position, t.elapsed_ms, t.error, t.params?.seed, t.params?.lora_id, t.params?.lora_name, t.params?.lora_effect, t.params?.lora_scale, t.params?.expanded_prompt, t.params?.expand_note,
      t.params?.anti_liquify, t.params?.lip_sync, t.params?.lipsync_status, t.params?.lipsync_frames, t.params?.lipsync_note,
      t.params?.subtitle_enabled, (t.params?.subtitle_langs || []).join(","), t.params?.subtitle_status,
      t.params?.subtitle_note, t.params?.subtitle_count, t.params?.subtitle_preview, t.result?.item?.url
    ].join("|");
  }

  function buildTaskCardHTML(t) {
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "渲染中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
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
    if (t.params?.anti_liquify) chips.push(`<span class="task-meta-chip">🛡️ <strong>防液化高画质</strong></span>`);
    const lipEnabled = !!t.params?.lip_sync;
    const lipStatus = t.params?.lipsync_status || "";
    const lipNote = t.params?.lipsync_note || "";
    const lipFrames = Number(t.params?.lipsync_frames) || 0;
    if (lipEnabled) {
      if (lipStatus === "synced") {
        chips.push(`<span class="task-meta-chip subtitle-chip-ok">👄 <strong>已对口型 · ${lipFrames} 帧</strong></span>`);
      } else if (!lipStatus) {
        chips.push(`<span class="task-meta-chip">👄 <strong>AI 对口型</strong></span>`);
      }
    }
    const loraChip = formatLoraChip(t.params);
    if (loraChip) chips.push(loraChip);
    const seedTag = t.params?.seed ? ` · seed ${esc(t.params.seed)}` : "";
    const expandedPrompt = t.params?.expanded_prompt || "";
    const expandNote = t.params?.expand_note || "";
    const subEnabled = !!t.params?.subtitle_enabled;
    const subStatus = t.params?.subtitle_status || "";
    const subNote = t.params?.subtitle_note || "";
    const subPreview = t.params?.subtitle_preview || "";
    const subCount = Number(t.params?.subtitle_count) || 0;
    const subLangLabel = formatSubtitleLangLabel(t.params?.subtitle_langs);
    if (subEnabled && subLangLabel) {
      if (subStatus === "burned") {
        chips.push(`<span class="task-meta-chip subtitle-chip-ok">🎬 <strong>硬字幕 · ${esc(subLangLabel)}${subCount > 0 ? ` (${subCount}条)` : ""}</strong></span>`);
      } else if (!subStatus) {
        chips.push(`<span class="task-meta-chip">🎬 <strong>硬字幕 · ${esc(subLangLabel)}</strong></span>`);
      }
    }

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>${esc(t.params?.task || "")} · ${t.params?.num_inference_steps || ""}步${seedTag}</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-elapsed-id="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-eta-id="${esc(t.id)}">${formatEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm vid-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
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
      ${subPreview ? `<details class="task-expanded-box"><summary>🎬 查看已烧录同步硬字幕内容（${subCount} 条 · ${esc(subLangLabel)}）</summary><div class="task-expanded-text" style="white-space:pre-wrap">${esc(subPreview)}</div></details>` : ""}
      ${expandNote ? `<div class="task-expand-warn">${esc(expandNote)}</div>` : ""}
      ${lipNote ? `<div class="task-expand-warn">${esc(lipNote)}</div>` : ""}
      ${subNote ? `<div class="task-expand-warn">${esc(subNote)}</div>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div><video controls playsinline preload="metadata" src="${esc(item.url)}" style="width:100%;max-height:380px;border-radius:8px;background:#000"></video>
        <div class="row" style="margin-top:8px;flex-wrap:wrap"><a class="btn btn-sm btn-primary" href="${esc(item.url)}" download="${esc(item.filename)}">下载 MP4</a>
        <button type="button" class="btn btn-sm vid-del" data-id="${esc(t.id)}">删除记录</button>
        <button type="button" class="btn btn-danger btn-sm vid-del-file" data-id="${esc(t.id)}">删除含文件</button>
        <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)}${t.total_steps > 0 ? ` · ${t.total_steps} 步` : ""}${t.step_rate ? ` · ${esc(t.step_rate)}` : ""}${t.result?.inference_time_s ? ` · 推理 ${esc(t.result.inference_time_s)}s` : ""}</span></div></div>`
      : (!isActive ? `<div class="row" style="margin-top:6px"><button type="button" class="btn btn-sm vid-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  function renderTasks(tasks) {
    const box = $("#vid-task-list");
    if (!tasks.length) {
      cardSigs.clear();
      etaCeilingByTask.clear();
      etaStatusByTask.clear();
      box.innerHTML = `<div style="color:var(--text-muted)">暂无音视频任务。生成耗时通常在数十秒至数分钟，系统将在此实时显示渲染进度并持久落盘。</div>`;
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
      if (!card) {
        card = document.createElement("div");
        card.dataset.taskId = t.id;
      }
      if (cardSigs.get(t.id) !== sig) {
        card.className = `task-card task-status-${t.status}`;
        card.innerHTML = buildTaskCardHTML(t);
        card.querySelectorAll(".vid-cancel").forEach(b => b.addEventListener("click", async () => {
          await apiFetch(`/api/tasks/${b.dataset.id}`, { method: "DELETE" }); toast("已请求取消任务"); loadTasks();
        }));
        card.querySelectorAll(".vid-del").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, false)));
        card.querySelectorAll(".vid-del-file").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, true)));
        cardSigs.set(t.id, sig);
      }
      if (box.children[idx] !== card) box.insertBefore(card, box.children[idx] || null);
    });
  }

  async function deleteTask(id, deleteFile) {
    if (deleteFile && !confirm("确认同时删除该任务记录以及磁盘视频文件和画廊条目？此操作不可撤销。")) return;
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
      const resp = await apiFetch("/api/tasks?kind=video", { method: "DELETE" });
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
  document.addEventListener("srvor:ready", loadTasks);
  document.addEventListener("srvor:tab", e => { if (e.detail === "video") loadTasks(); });
})();
