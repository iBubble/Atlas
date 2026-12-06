(() => {
  const { $, esc, toast, formatDuration, formatSec, formatBytes, apiFetch } = window.SRVOR;

  const ALLOWED_AUDIO_EXT = /\.(mp3|wav|flac|m4a|ogg)$/i;
  const TEXT_PRESETS = [
    { label: "品牌推介", text: "大家好，我是皮休科技的发明人李峰，现在由我们的声音克隆引擎为您播报最新成果，欢迎打造属于自己的 AI 品牌之声！" },
    { label: "新闻播报", text: "欢迎收听今天的技术快报：新一代高保真声纹克隆与音视频合成系统已经正式上线，支持自然语言朗读与全曲音色迁移。" },
    { label: "故事旁白", text: "夜色轻轻落在城市边缘，风穿过安静的街道，每一个微小的灵感都在此刻悄然苏醒。" },
    { label: "英文口播", text: "Hello everyone, welcome to Pixiu Tech AI Studio. Today I am testing natural voice cloning with crystal clear fidelity." },
  ];

  let sourceMode = "text"; // text | audio（默认直接展示文字自然朗读输入框）
  let voiceMode = "library"; // library | upload
  let srcFile = null;
  let srcPreviewUrl = "";
  let voiceUploadUrl = "";
  let voiceSampleUrl = "";
  let voicesCache = [];
  let gallerySongs = [];
  let pollTimer = null;
  let tickTimer = null;
  let lastSyncAt = Date.now();
  let lastTasks = [];
  const cardSigs = new Map();
  const etaCeilingByTask = new Map();
  const etaStatusByTask = new Map();

  function buildDownloadUrl(url) {
    if (!url) return "";
    return `${url}${url.includes("?") ? "&" : "?"}download=1`;
  }

  function render() {
    const root = $("#tab-voiceclone");
    if (!root) return;
    const presetHTML = TEXT_PRESETS.map((p, i) => `<button type="button" class="btn btn-sm vc-text-preset" data-idx="${i}">${esc(p.label)}</button>`).join("");
    root.innerHTML = `
      <div class="workspace-grid">
        <form class="card stack scroll-y" id="vc-form">
          <div class="panel-head">
            <div>
              <h2>🧬 AI 声音克隆工坊（Seed-VC 44kHz）</h2>
              <div style="font-size:12px;color:var(--text-muted);margin-top:2px">支持导入原始音频换声，或输入文字直接用目标声纹播报；目标声音可选系统声纹库或即时上传音频片段。</div>
            </div>
          </div>

          <div class="music-section-box">
            <div class="music-section-head">
              <span class="music-section-title">第一步 · 选择要生成音频的内容</span>
            </div>
            <div class="vc-big-tabs" role="tablist">
              <button type="button" class="vc-big-tab active" data-src-mode="text">🗣️ 输入文字自然朗读（生成音频）</button>
              <button type="button" class="vc-big-tab" data-src-mode="audio">🎵 原始声音 / 歌曲换声</button>
            </div>

            <div id="vc-src-text-pane" class="stack">
              <div>
                <div class="music-label-row">
                  <label for="vc-text">输入要让目标声音用自然语言读出的文字</label>
                  <div class="row" style="gap:6px">
                    <span id="vc-text-stats" style="font-size:11.5px;color:var(--text-muted)">0 字</span>
                    <button type="button" id="vc-text-clear" class="btn btn-sm">清空</button>
                  </div>
                </div>
                <textarea id="vc-text" rows="5" placeholder="在此直接输入想要克隆声音说出的文字内容（支持中文、英文或中英混读，标点会自动控制自然停顿与语调）..."></textarea>
                <div class="music-preset-bar" style="margin-top:6px">
                  <span style="font-size:11.5px;color:var(--text-muted)">自然口播示例：</span>${presetHTML}
                </div>
              </div>
              <div class="field-grid">
                <div>
                  <label for="vc-tts-voice">基础发音韵律音色</label>
                  <select id="vc-tts-voice">
                    <option value="auto">智能匹配（按目标声纹男女音高与中英文自动选）</option>
                    <option value="zh-CN-YunxiNeural">中文男声 · 云希（自然清朗）</option>
                    <option value="zh-CN-YunjianNeural">中文男声 · 云健（浑厚沉稳）</option>
                    <option value="zh-CN-XiaoxiaoNeural">中文女声 · 晓晓（甜美自然）</option>
                    <option value="zh-CN-XiaoyiNeural">中文女声 · 晓伊（灵动知性）</option>
                    <option value="en-US-AndrewNeural">英文男声 · Andrew</option>
                    <option value="en-US-AriaNeural">英文女声 · Aria</option>
                  </select>
                </div>
                <div>
                  <label for="vc-tts-rate">朗读语速调节</label>
                  <select id="vc-tts-rate">
                    <option value="-25%">从容舒缓 (-25%)</option>
                    <option value="-15%">稍慢 (-15%)</option>
                    <option value="+0%" selected>自然标准语速 (0%)</option>
                    <option value="+15%">稍快 (+15%)</option>
                    <option value="+25%">紧凑轻快 (+25%)</option>
                  </select>
                </div>
              </div>
            </div>

            <div id="vc-src-audio-pane" class="stack hidden">
              <div id="vc-src-drop" class="music-dropzone" tabindex="0" role="button" aria-label="点击或拖拽上传原始音频">
                <input id="vc-src-file" type="file" accept=".mp3,.wav,.flac,.m4a,.ogg,audio/*" class="hidden" />
                <div class="music-dropzone-text" id="vc-src-label">点击或拖拽上传原始声音 / 歌曲文件</div>
                <div class="music-dropzone-sub">支持 .mp3 / .wav / .flac / .m4a / .ogg（人声或带伴奏歌曲均可）</div>
              </div>
              <div class="row" style="gap:6px">
                <select id="vc-src-gallery" style="flex:1;min-width:160px"><option value="">或从系统已有音频 / 歌曲库选择…</option></select>
                <button type="button" id="vc-src-clear-btn" class="btn btn-sm hidden">清空文件</button>
              </div>
              <audio id="vc-src-player" class="music-audio-player hidden" controls preload="metadata"></audio>
              <label class="prompt-expand-toggle"><input id="vc-preserve-bgm" type="checkbox" checked /><span>🎼 保留原音频背景伴奏/BGM（翻唱换声推荐；纯干声说话可取消勾选以跳过分离并提速）</span></label>
            </div>
          </div>

          <div class="music-voice-box">
            <div class="music-section-head">
              <span class="music-section-title">第二步 · 选择或上传目标声纹音色</span>
            </div>
            <div class="vc-big-tabs" role="tablist">
              <button type="button" class="vc-big-tab active" data-vc-mode="library">🎙️ 系统已有声纹</button>
              <button type="button" class="vc-big-tab" data-vc-mode="upload">📤 上传声音片段</button>
            </div>

            <div id="vc-target-lib-pane" class="stack">
              <div class="row" style="gap:6px">
                <select id="vc-voice-select" style="flex:1;min-width:160px"><option value="">正在加载声纹库…</option></select>
                <button type="button" id="vc-voice-refresh-btn" class="btn btn-sm">刷新</button>
                <button type="button" id="vc-voice-listen-btn" class="btn btn-sm hidden">🔊 试听</button>
                <button type="button" id="vc-voice-del-btn" class="btn btn-danger btn-sm hidden">删除</button>
              </div>
              <audio id="vc-voice-audio" class="music-audio-player hidden" controls preload="metadata"></audio>
            </div>

            <div id="vc-target-upload-pane" class="stack hidden">
              <div class="row" style="gap:6px">
                <input id="vc-voice-name" type="text" placeholder="声纹名称（选填，默认取文件名）" style="flex:1;min-width:130px" />
                <input id="vc-voice-file" type="file" accept=".mp3,.wav,.flac,.m4a,.ogg,audio/*" style="flex:1;min-width:160px" />
              </div>
              <audio id="vc-voice-upload-player" class="music-audio-player hidden" controls preload="metadata"></audio>
              <label class="prompt-expand-toggle"><input id="vc-save-voice" type="checkbox" checked /><span>💾 克隆后自动保存到系统声纹库（可在音乐创作 1~4 全流程直接复用）</span></label>
            </div>
          </div>

          <div class="music-section-box">
            <div class="field-grid">
              <div>
                <label for="vc-steps">扩散保真步数：<strong id="vc-steps-val">12</strong> 步</label>
                <input id="vc-steps" type="range" min="8" max="24" step="2" value="12" />
              </div>
              <div>
                <label for="vc-format">输出音频格式</label>
                <select id="vc-format">
                  <option value="flac">FLAC · 48 kHz 无损（推荐）</option>
                  <option value="wav">WAV · 无压缩母带</option>
                  <option value="mp3">MP3 · 320k 轻量分享</option>
                </select>
              </div>
            </div>
            <label class="prompt-expand-toggle"><input id="vc-auto-pitch" type="checkbox" checked /><span>🎚️ 自动音域适配移调（推荐，跨男女高音自动保真不破音）</span></label>
          </div>

          <button type="submit" class="btn btn-primary btn-full" id="vc-submit-btn">🗣️ 用目标声纹自然朗读并生成音频</button>
        </form>

        <div class="card stack scroll-y">
          <div class="row" style="justify-content:space-between">
            <h3 style="margin:0">声音克隆队列 & 成品试听</h3>
            <div class="row" style="gap:6px">
              <button type="button" id="vc-clear-btn" class="btn btn-sm">清空已结束</button>
              <button type="button" id="vc-refresh-btn" class="btn btn-sm">刷新队列</button>
            </div>
          </div>
          <div id="vc-task-list" class="stack"></div>
        </div>
      </div>`;
    bindEvents();
  }

  function bindEvents() {
    $("#tab-voiceclone").querySelectorAll("[data-src-mode]").forEach(btn => {
      btn.addEventListener("click", () => switchSourceMode(btn.dataset.srcMode));
    });
    $("#tab-voiceclone").querySelectorAll("[data-vc-mode]").forEach(btn => {
      btn.addEventListener("click", () => switchVoiceMode(btn.dataset.vcMode));
    });
    $("#tab-voiceclone").querySelectorAll(".vc-text-preset").forEach(btn => {
      btn.addEventListener("click", () => {
        const p = TEXT_PRESETS[Number(btn.dataset.idx)];
        if (p) {
          $("#vc-text").value = p.text;
          updateTextStats();
        }
      });
    });
    $("#vc-text")?.addEventListener("input", updateTextStats);
    $("#vc-text-clear")?.addEventListener("click", () => {
      const el = $("#vc-text");
      if (el) { el.value = ""; updateTextStats(); el.focus(); }
    });
    $("#vc-voice-file")?.addEventListener("change", e => {
      const vf = e.target.files?.[0];
      const aud = $("#vc-voice-upload-player");
      if (!aud) return;
      if (voiceUploadUrl) { URL.revokeObjectURL(voiceUploadUrl); voiceUploadUrl = ""; }
      if (!vf) { aud.removeAttribute("src"); aud.classList.add("hidden"); return; }
      voiceUploadUrl = URL.createObjectURL(vf);
      aud.src = voiceUploadUrl;
      aud.classList.remove("hidden");
    });

    const dz = $("#vc-src-drop");
    const fileIn = $("#vc-src-file");
    dz.addEventListener("click", () => fileIn.click());
    dz.addEventListener("keydown", e => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); fileIn.click(); } });
    dz.addEventListener("dragover", e => { e.preventDefault(); dz.classList.add("is-dragover"); });
    dz.addEventListener("dragleave", () => dz.classList.remove("is-dragover"));
    dz.addEventListener("drop", e => {
      e.preventDefault();
      dz.classList.remove("is-dragover");
      if (e.dataTransfer?.files?.[0]) setSrcFile(e.dataTransfer.files[0]);
    });
    fileIn.addEventListener("change", e => { if (e.target.files?.[0]) setSrcFile(e.target.files[0]); });
    $("#vc-src-clear-btn").addEventListener("click", clearSrcFile);
    $("#vc-src-gallery").addEventListener("change", () => {
      if ($("#vc-src-gallery").value) clearSrcFile(true);
    });

    $("#vc-voice-refresh-btn").addEventListener("click", () => loadVoices());
    $("#vc-voice-select").addEventListener("change", syncVoiceButtons);
    $("#vc-voice-listen-btn").addEventListener("click", playVoiceSample);
    $("#vc-voice-del-btn").addEventListener("click", deleteSelectedVoice);
    $("#vc-steps").addEventListener("input", () => { $("#vc-steps-val").textContent = $("#vc-steps").value; });

    $("#vc-form").addEventListener("submit", submitCloneTask);
    $("#vc-refresh-btn").addEventListener("click", loadTasks);
    $("#vc-clear-btn").addEventListener("click", clearFinishedTasks);
  }

  function updateTextStats() {
    const el = $("#vc-text");
    const st = $("#vc-text-stats");
    if (!el || !st) return;
    const len = (el.value || "").trim().length;
    if (!len) { st.textContent = "0 字"; return; }
    const estAudioSec = Math.max(1, Math.round(len / 4.2));
    st.textContent = `${len} 字 · 约 ${estAudioSec} 秒语音`;
  }

  function switchSourceMode(mode) {
    sourceMode = mode === "text" ? "text" : "audio";
    $("#tab-voiceclone").querySelectorAll("[data-src-mode]").forEach(b => b.classList.toggle("active", b.dataset.srcMode === sourceMode));
    $("#vc-src-audio-pane")?.classList.toggle("hidden", sourceMode !== "audio");
    $("#vc-src-text-pane")?.classList.toggle("hidden", sourceMode !== "text");
    const btn = $("#vc-submit-btn");
    if (btn) {
      btn.textContent = sourceMode === "text" ? "🗣️ 用目标声纹自然朗读并生成音频" : "🧬 开始原始音频声音克隆";
    }
  }

  function switchVoiceMode(mode) {
    voiceMode = mode === "upload" ? "upload" : "library";
    $("#tab-voiceclone").querySelectorAll("[data-vc-mode]").forEach(b => b.classList.toggle("active", b.dataset.vcMode === voiceMode));
    $("#vc-target-lib-pane")?.classList.toggle("hidden", voiceMode !== "library");
    $("#vc-target-upload-pane")?.classList.toggle("hidden", voiceMode !== "upload");
  }

  function setSrcFile(file) {
    const isAud = (file.type && file.type.startsWith("audio/")) || ALLOWED_AUDIO_EXT.test(file.name || "");
    if (!isAud) { toast("仅支持 .mp3 / .wav / .flac / .m4a / .ogg 音频文件", "err"); return; }
    if (srcPreviewUrl) URL.revokeObjectURL(srcPreviewUrl);
    srcFile = file;
    srcPreviewUrl = URL.createObjectURL(file);
    $("#vc-src-gallery").value = "";
    $("#vc-src-label").textContent = `已选文件：${file.name} (${formatBytes(file.size)})`;
    $("#vc-src-clear-btn").classList.remove("hidden");
    const aud = $("#vc-src-player");
    aud.src = srcPreviewUrl;
    aud.classList.remove("hidden");
  }

  function clearSrcFile(keepGallery) {
    srcFile = null;
    if (srcPreviewUrl) { URL.revokeObjectURL(srcPreviewUrl); srcPreviewUrl = ""; }
    if ($("#vc-src-file")) $("#vc-src-file").value = "";
    if (!keepGallery && $("#vc-src-gallery")) $("#vc-src-gallery").value = "";
    $("#vc-src-label").textContent = "点击或拖拽上传原始声音 / 歌曲文件";
    $("#vc-src-clear-btn")?.classList.add("hidden");
    const aud = $("#vc-src-player");
    if (aud) { aud.removeAttribute("src"); aud.classList.add("hidden"); }
  }

  function syncVoiceButtons() {
    const vid = $("#vc-voice-select")?.value || "";
    $("#vc-voice-listen-btn")?.classList.toggle("hidden", !vid);
    $("#vc-voice-del-btn")?.classList.toggle("hidden", !vid);
    if (!vid) $("#vc-voice-audio")?.classList.add("hidden");
  }

  async function loadVoices(preferredId) {
    const sel = $("#vc-voice-select");
    if (!sel) return;
    const prev = preferredId !== undefined ? preferredId : sel.value;
    try {
      const resp = await apiFetch("/api/music/voices");
      if (!resp.ok) return;
      const data = await resp.json();
      const list = Array.isArray(data.voices) ? data.voices : [];
      voicesCache = list;
      if (!list.length) {
        sel.innerHTML = `<option value="">暂无已学习声纹，请切换至「📤 上传声音片段」导入</option>`;
      } else {
        sel.innerHTML = list.map(v =>
          `<option value="${esc(v.id)}">🎙️ ${esc(v.name)} · ${esc(v.pitch_label || "")} (${esc((v.duration_s || 0).toFixed(1))}s)</option>`
        ).join("");
        if (prev && list.some(v => v.id === prev)) sel.value = prev;
      }
      syncVoiceButtons();
    } catch (_) {}
  }

  async function loadGalleryAudio() {
    const sel = $("#vc-src-gallery");
    if (!sel) return;
    try {
      const resp = await apiFetch("/api/gallery?type=music&limit=50");
      if (!resp.ok) return;
      const data = await resp.json();
      gallerySongs = (data.items || []).filter(it => it.media_type === "music");
      sel.innerHTML = `<option value="">或从系统已有音频 / 歌曲库选择…</option>` + gallerySongs.map(it =>
        `<option value="${esc(it.filename)}">${esc(it.filename)} · ${esc(String(it.prompt || it.style || "").slice(0, 32))}</option>`
      ).join("");
    } catch (_) {}
  }

  async function playVoiceSample() {
    const vid = $("#vc-voice-select")?.value || "";
    if (!vid) return;
    const aud = $("#vc-voice-audio");
    try {
      const resp = await apiFetch(`/api/music/voices/${encodeURIComponent(vid)}/sample`);
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      const blob = await resp.blob();
      if (voiceSampleUrl) URL.revokeObjectURL(voiceSampleUrl);
      voiceSampleUrl = URL.createObjectURL(blob);
      aud.src = voiceSampleUrl;
      aud.classList.remove("hidden");
      await aud.play().catch(() => {});
    } catch (err) {
      toast("加载声纹试听失败：" + err.message, "err");
    }
  }

  async function deleteSelectedVoice() {
    const vid = $("#vc-voice-select")?.value || "";
    if (!vid) return;
    const found = voicesCache.find(v => v.id === vid);
    if (!confirm(`确认删除已学习的声纹「${found?.name || vid}」？`)) return;
    try {
      const resp = await apiFetch(`/api/music/voices/${encodeURIComponent(vid)}`, { method: "DELETE" });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      await loadVoices("");
      toast("已删除声纹档案", "ok");
    } catch (err) {
      toast("删除声纹失败：" + err.message, "err");
    }
  }

  async function submitCloneTask(e) {
    e.preventDefault();
    const fd = new FormData();
    fd.append("source_mode", sourceMode);
    if (sourceMode === "text") {
      const txt = ($("#vc-text")?.value || "").trim();
      if (!txt) { toast("请输入要转换为目标声音的文字内容", "err"); $("#vc-text")?.focus(); return; }
      fd.append("text", txt);
      fd.append("tts_voice", $("#vc-tts-voice")?.value || "auto");
      fd.append("tts_rate", $("#vc-tts-rate")?.value || "+0%");
      fd.append("preserve_bgm", "false");
    } else {
      const gFile = $("#vc-src-gallery")?.value || "";
      if (srcFile) {
        fd.append("source_audio", srcFile, srcFile.name);
      } else if (gFile) {
        fd.append("source_gallery_file", gFile);
      } else {
        toast("请上传原始声音文件，或从系统音频库选择", "err");
        return;
      }
      fd.append("preserve_bgm", $("#vc-preserve-bgm")?.checked ? "true" : "false");
    }

    if (voiceMode === "upload") {
      const vf = $("#vc-voice-file")?.files?.[0] || null;
      if (!vf) { toast("请选择要作为目标音色的声音片段文件", "err"); return; }
      const vname = ($("#vc-voice-name")?.value || "").trim() || vf.name.replace(/\.[^.]+$/, "");
      fd.append("voice_audio", vf, vf.name);
      fd.append("voice_name", vname);
      fd.append("save_voice", $("#vc-save-voice")?.checked ? "true" : "false");
    } else {
      const vid = $("#vc-voice-select")?.value || "";
      if (!vid) { toast("请先选择系统已有声纹，或切换至「上传声音片段」", "err"); return; }
      const found = voicesCache.find(v => v.id === vid);
      fd.append("voice_id", vid);
      fd.append("voice_name", found?.name || vid);
    }

    fd.append("auto_pitch", $("#vc-auto-pitch")?.checked ? "true" : "false");
    fd.append("diffusion_steps", $("#vc-steps")?.value || "12");
    fd.append("output_format", $("#vc-format")?.value || "flac");

    const btn = $("#vc-submit-btn");
    btn.disabled = true;
    try {
      const resp = await apiFetch("/api/voiceclone/tasks", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(`声音克隆任务已入队 (${data.id || "ok"})`, "ok");
      if (voiceMode === "upload" && $("#vc-save-voice")?.checked) setTimeout(() => loadVoices(), 1200);
      await loadTasks();
      ensurePolling();
    } catch (err) {
      toast("提交声音克隆失败：" + err.message, "err");
    } finally {
      btn.disabled = false;
    }
  }

  function formatVoiceCloneEtaText(t, deltaSec) {
    const prev = etaStatusByTask.get(t.id);
    const serverEta = typeof t.eta_seconds === "number" ? t.eta_seconds : -1;
    if (!prev || prev.status !== t.status || prev.stage !== t.stage || prev.serverEta !== serverEta) {
      etaCeilingByTask.delete(t.id);
    }
    etaStatusByTask.set(t.id, { status: t.status, stage: t.stage, serverEta });

    if (serverEta >= 0) {
      let rem = Math.max(0, serverEta - deltaSec);
      if (etaCeilingByTask.has(t.id)) rem = Math.min(rem, etaCeilingByTask.get(t.id));
      etaCeilingByTask.set(t.id, rem);
      if (rem > 0) return formatSec(rem);
      if (t.status === "queued") return "即将开始";
      return t.stage === "decoding" ? "即将完成" : "推理收尾中…";
    }
    if (t.status === "queued") return "等待调度";
    return t.stage === "decoding" ? "即将完成" : "估算中";
  }

  function buildTaskCardHTML(t) {
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "克隆合成中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 35)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 20) : pct);
    const stageLabel = t.stage_label || (t.status === "running" ? "Seed-VC CPU 声纹迁移与母带渲染中…" : stLabel);
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
    const fmt = String(t.params?.format || item?.params?.format || "flac").toUpperCase();
    const srcModeLabel = t.params?.source_mode === "text" ? "🗣️ 文字自然朗读" : "🎵 原始音频换声";
    const vName = t.result?.voice_name || t.params?.voice_name || "";
    const durS = t.result?.duration_s ?? item?.params?.duration_s;
    const dlUrl = item ? buildDownloadUrl(item.url) : "";

    const chips = [`<span class="task-meta-chip">${srcModeLabel}</span>`];
    if (t.status === "queued" && t.queue_position > 0) chips.push(`<span class="task-meta-chip">排队位次 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    if (vName) chips.push(`<span class="task-meta-chip">🎙️ <strong>${esc(vName)}</strong></span>`);
    if (durS) chips.push(`<span class="task-meta-chip">时长 <strong>${Number(durS).toFixed(1)}s</strong></span>`);
    if (t.result?.tts_voice) chips.push(`<span class="task-meta-chip">TTS <strong>${esc(t.result.tts_voice)}</strong></span>`);

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>${esc(fmt)} · Seed-VC</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-elapsed-id="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-eta-id="${esc(t.id)}">${formatVoiceCloneEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm vc-cancel" data-id="${esc(t.id)}">取消</button>` : ""}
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
        ${isActive && t.progress_detail ? `<div class="vc-progress-detail">${esc(t.progress_detail)}</div>` : ""}
      </div>
      ${t.prompt ? `<div style="font-size:12.5px"><strong>内容：</strong>${esc(t.prompt)}</div>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div class="music-audio-box">
          <audio class="music-audio-player" controls preload="metadata" src="${esc(item.url)}"></audio>
          <div class="row" style="flex-wrap:wrap;gap:6px">
            <a class="btn btn-sm btn-primary" href="${esc(dlUrl)}" download="${esc(item.filename)}">下载 ${esc(fmt)}</a>
            <a class="btn btn-sm" href="/gallery?type=music">作品画廊</a>
            <button type="button" class="btn btn-sm vc-del" data-id="${esc(t.id)}">删除记录</button>
            <button type="button" class="btn btn-danger btn-sm vc-del-file" data-id="${esc(t.id)}">删除含文件</button>
            <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)} · ${formatBytes(item.size_bytes)}</span>
          </div>
        </div>` : `<div class="row"><button type="button" class="btn btn-sm vc-del" data-id="${esc(t.id)}">删除记录</button></div>`}`;
  }

  function renderTasks(tasks) {
    const box = $("#vc-task-list");
    if (!box) return;
    if (!tasks.length) {
      box.innerHTML = `<div class="empty-state">暂无声音克隆任务，可在左侧上传原始音频或输入文字开始合成。</div>`;
      cardSigs.clear();
      return;
    }
    const existing = new Map();
    box.querySelectorAll(".task-card").forEach(el => existing.set(el.dataset.id, el));
    const alive = new Set(tasks.map(t => t.id));
    for (const [id, el] of existing.entries()) {
      if (!alive.has(id)) { el.remove(); cardSigs.delete(id); }
    }
    tasks.forEach((t, idx) => {
      const sig = [t.status, t.stage, t.stage_label, t.progress, t.eta_seconds, t.progress_detail, t.queue_position, t.elapsed_ms, t.error, t.result?.item?.url].join("|");
      let card = existing.get(t.id);
      if (!card || cardSigs.get(t.id) !== sig) {
        if (!card) { card = document.createElement("div"); card.className = "task-card"; card.dataset.id = t.id; }
        card.innerHTML = buildTaskCardHTML(t);
        card.querySelector(".vc-cancel")?.addEventListener("click", async () => {
          await apiFetch(`/api/tasks/${encodeURIComponent(t.id)}`, { method: "DELETE" });
          loadTasks();
        });
        card.querySelector(".vc-del")?.addEventListener("click", () => deleteTask(t.id, false));
        card.querySelector(".vc-del-file")?.addEventListener("click", () => deleteTask(t.id, true));
        cardSigs.set(t.id, sig);
      }
      if (box.children[idx] !== card) box.insertBefore(card, box.children[idx] || null);
    });
  }

  async function deleteTask(id, deleteFile) {
    if (deleteFile && !confirm("确认同时删除该克隆任务及磁盘音频文件？")) return;
    const resp = await apiFetch(`/api/tasks/${encodeURIComponent(id)}${deleteFile ? "?delete_file=1" : ""}`, { method: "DELETE" });
    if (resp.ok) loadTasks();
  }

  async function clearFinishedTasks() {
    const resp = await apiFetch("/api/tasks?kind=voiceclone", { method: "DELETE" });
    const d = resp.ok ? await resp.json().catch(() => ({})) : {};
    toast(d.deleted ? `已清空 ${d.deleted} 条记录` : "暂无可清空记录", "ok");
    loadTasks();
  }

  async function loadTasks() {
    try {
      const resp = await apiFetch("/api/tasks?kind=voiceclone");
      if (!resp.ok) return;
      const data = await resp.json().catch(() => ({}));
      lastTasks = Array.isArray(data.tasks) ? data.tasks : [];
      lastSyncAt = Date.now();
      renderTasks(lastTasks);
      if (lastTasks.some(t => t.status === "queued" || t.status === "running")) ensurePolling();
      else stopPolling();
    } catch (_) {}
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
      if (etaEl) etaEl.textContent = formatVoiceCloneEtaText(t, deltaSec);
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

  document.addEventListener("DOMContentLoaded", render);
  document.addEventListener("srvor:ready", () => { loadTasks(); loadVoices(); loadGalleryAudio(); });
  document.addEventListener("srvor:tab", e => { if (e.detail === "voiceclone") { loadTasks(); loadVoices(); loadGalleryAudio(); } });
})();
