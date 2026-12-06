(() => {
  const { $, esc, toast, formatDuration, formatSec, formatBytes, apiFetch, openLightbox, openGalleryImagePicker, compressImageFile } = window.SRVOR;

  const STYLE_PRESETS = [
    {
      label: "国风流行抒情",
      style: "cinematic mandopop ballad, guzheng and warm piano, soaring strings, expressive female vocal, emotional, 84 bpm",
      lyrics: "[intro]\n\n[verse]\n青石巷口微雨落满旧屋檐\n油纸伞下谁的背影渐行渐远\n\n[chorus]\n愿化作晚风拂过你的眉间\n穿越山海仍记起那年灯火缠绵\n\n[outro]\n",
    },
    {
      label: "赛博霓虹 Synthwave",
      style: "upbeat 80s synthwave pop, shimmering analog arpeggios, punchy retro drums, driving bassline, bright male vocal, 118 bpm",
      lyrics: "[intro]\n\n[verse]\nNeon rivers glowing in the midnight rain\nRunning through the skyline chasing electric dreams\n\n[chorus]\nTurn the city lights up to the starlit sky\nWe are burning brighter as the night flies by\n\n[bridge]\nHold onto the rhythm, never fade away\n\n[outro]\n",
    },
    {
      label: "治愈民谣吉他",
      style: "warm indie folk acoustic guitar, soft cello harmony, intimate clear vocal, cozy sunrise atmosphere, 92 bpm",
      lyrics: "[verse]\n清晨第一缕光穿过半开的窗台\n咖啡香气陪着风轻轻摇摆\n\n[chorus]\n把所有烦恼都写进温柔的节拍\n平凡的今天也值得认真去热爱\n\n[outro]\n",
    },
    {
      label: "史诗电影配乐",
      style: "epic orchestral cinematic soundtrack, grand brass and taiko percussion, ethereal choir harmonies, dramatic build-up, 100 bpm",
      lyrics: "[intro]\n\n[verse]\nBeyond the northern ridge the golden dawn awakes\nA thousand echoes rise across the silver lakes\n\n[chorus]\nRise into the thunder, sail into the light\nCarry every promise through the endless night\n\n[outro]\n",
    },
  ];

  const LYRIC_TAGS = ["[intro]", "[verse]", "[chorus]", "[bridge]", "[outro]"];
  const ALLOWED_AUDIO_EXT = /\.(mp3|wav|flac|m4a)$/i;
  const SUBTITLE_STYLES = [
    { id: "classic", name: "现代净白", desc: "清晰百搭黑边" },
    { id: "brush_ink", name: "水墨狂草", desc: "马善政毛笔行书" },
    { id: "cursive_wind", name: "龙藏行草", desc: "潇洒手写散文" },
    { id: "xiaowei_art", name: "站酷小薇", desc: "文艺画报雕版体" },
    { id: "neon_cyber", name: "赛博霓虹", desc: "电青紫粉双辉光" },
    { id: "gold_luxury", name: "香槟鎏金", desc: "电影大片浮雕金" },
    { id: "cinnabar_seal", name: "朱砂丹印", desc: "国风毛笔朱红边" },
    { id: "aurora_dream", name: "极光梦幻", desc: "粉晶蓝光柔和晕" },
    { id: "retro_amber", name: "复古胶片", desc: "港风暖橘斜体字" },
    { id: "minimal_float", name: "极简清透", desc: "轻盈细字柔影" },
  ];

  let refAudioFile = null;
  let refAudioPreviewUrl = "";
  let voicesCache = [];
  let voiceSampleUrl = "";
  let voiceSourceMode = "none"; // none | library | upload
  let mtvSubtitleStyle = "classic";
  let mtvRefItems = []; // { kind: 'file'|'gallery', file?, filename?, preview, url?, label, prompt? }
  let mtvSongsCache = [];
  let mtvSegments = [];
  let mtvLocalDurationS = 0;
  let mtvPreviewKey = "";
  let mtvLocalAudioPreviewUrl = "";
  let pollTimer = null;
  let tickTimer = null;
  let lastTasks = [];
  let lastSyncAt = 0;
  let activeWorkflow = "create";
  let aiDraftBackup = null;
  let img2SongItems = []; // { kind: 'file'|'gallery', file?, filename?, preview, url?, label, prompt? }
  let img2SongSceneSummary = "";
  let img2SongTitle = "";
  let autoMtvModeTouched = false;
  const cardSigs = new Map();
  const etaCeilingByTask = new Map();
  const etaStatusByTask = new Map();

  function buildDownloadUrl(url) {
    if (!url) return "";
    return `${url}${url.includes("?") ? "&" : "?"}download=1`;
  }

  function formatAudioSec(sec) {
    const n = Number(sec);
    if (!Number.isFinite(n) || n <= 0) return "";
    const m = Math.floor(n / 60);
    const s = (n % 60).toFixed(1).replace(/\.0$/, "");
    return m > 0 ? `${m}分${s}秒` : `${s}秒`;
  }

  async function copyText(text, label) {
    const value = String(text ?? "");
    if (!value) { toast("暂无可复制内容", "err"); return; }
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(value);
      } else {
        const ta = document.createElement("textarea");
        ta.value = value;
        ta.setAttribute("readonly", "");
        ta.style.position = "fixed";
        ta.style.top = "-9999px";
        document.body.appendChild(ta);
        ta.select();
        const ok = document.execCommand("copy");
        ta.remove();
        if (!ok) throw new Error("浏览器拒绝写入剪贴板");
      }
      toast(`已复制${label ? "：" + label : ""}`, "ok");
    } catch (err) {
      toast("复制失败：" + err.message, "err");
    }
  }

  function downloadTextFile(text, filename) {
    const content = String(text ?? "");
    if (!content.trim()) { toast("当前乐谱为空，无法下载", "err"); return; }
    const blob = new Blob([content], { type: "text/plain;charset=utf-8" });
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = filename || "yue2_score.abc";
    a.style.display = "none";
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10000);
    toast(`已下载 ${a.download}`, "ok");
  }

  function insertAtCursor(textarea, snippet) {
    if (!textarea) return;
    const start = textarea.selectionStart ?? textarea.value.length;
    const end = textarea.selectionEnd ?? textarea.value.length;
    const before = textarea.value.slice(0, start);
    const after = textarea.value.slice(end);
    const prefix = before && !before.endsWith("\n") ? "\n" : "";
    const suffix = after && !after.startsWith("\n") ? "\n" : "\n";
    const inserted = `${prefix}${snippet}${suffix}`;
    textarea.value = before + inserted + after;
    const pos = before.length + inserted.length;
    textarea.focus();
    textarea.setSelectionRange(pos, pos);
  }

  function renderPane() {
    const pane = $("#tab-music");
    if (!pane) return;
    const presetHTML = STYLE_PRESETS.map((p, i) =>
      `<button type="button" class="music-chip-btn mus-preset" data-idx="${i}">${esc(p.label)}</button>`
    ).join("");
    const tagHTML = LYRIC_TAGS.map(tag =>
      `<button type="button" class="music-chip-btn mus-tag" data-tag="${esc(tag)}">+ ${esc(tag)}</button>`
    ).join("");
    const subStyleOptHTML = SUBTITLE_STYLES.map(s =>
      `<option value="${esc(s.id)}">${esc(s.name)}（${esc(s.desc)}）</option>`
    ).join("");

    pane.innerHTML = `
      <div class="music-grid">
        <form id="mus-form" class="card stack scroll-y">
          <div>
            <h3 style="margin:0">YuE2-3B 音乐创作 & SheetSage2 翻唱工作台</h3>
            <div style="font-size:12px;color:var(--text-muted);margin-top:2px">常驻 NPU 7（:29109），支持文生歌曲、图生歌曲、白盒 ABC 乐谱、翻唱及一键直出 MV，输出 48 kHz 立体声。</div>
          </div>

          <div class="music-workflow-nav" role="tablist" aria-label="音乐创作工作流">
            <button type="button" class="music-wf-btn active" data-wf="create">1. 原创文生歌曲</button>
            <button type="button" class="music-wf-btn" data-wf="img2song">2. 🖼️ 图生歌曲</button>
            <button type="button" class="music-wf-btn" data-wf="abc">3. 白盒 ABC 乐谱</button>
            <button type="button" class="music-wf-btn" data-wf="cover">4. 参考音频翻唱</button>
            <button type="button" class="music-wf-btn" data-wf="mtv">5. 🎬 生成 MTV</button>
          </div>

          <div id="mus-sec-img2song" class="music-section-box hidden">
            <div class="music-section-head">
              <span class="music-section-title">🖼️ 图生歌曲工坊（Qwen3.8 多模态读图 + YuE2-3B 谱曲）</span>
              <span class="upload-spec-hint" id="mus-img-count">0 / 4</span>
            </div>
            <div id="mus-img-dropzone" class="music-dropzone" tabindex="0" role="button" aria-label="点击或拖拽上传图片用于图生歌曲">
              <input id="mus-img-files" type="file" accept="image/png,image/jpeg,image/webp" multiple class="hidden" />
              <div class="music-dropzone-text">点击选择或拖拽 1~4 张图片到此区域</div>
              <div class="music-dropzone-sub">AI 将赏析画面意境、光线情绪与故事脉络，自动谱写匹配曲风与分段歌词</div>
            </div>
            <div class="row" style="gap:8px;flex-wrap:wrap;align-items:center">
              <button type="button" id="mus-img-pick-btn" class="btn btn-sm">📤 选择本地图片</button>
              <button type="button" id="mus-img-gallery-btn" class="btn btn-sm">🖼️ 从作品画廊选择</button>
              <button type="button" id="mus-img-clear-btn" class="btn btn-sm hidden">清空图片</button>
              <span style="font-size:11.5px;color:var(--text-muted)">点击缩略图可高清预览</span>
            </div>
            <div id="mus-img-thumbs" class="thumb-list"></div>
            <div>
              <label for="mus-img-hint">补充创作要求或心情倾向（选填，留空则完全由画面意境启发）</label>
              <input id="mus-img-hint" type="text" placeholder="例如：写成适合毕业回忆的温暖民谣 / 偏赛博迷幻夜色氛围" />
            </div>
            <div class="music-ai-bar">
              <select id="mus-img-lang" aria-label="图生歌词语种">
                <option value="zh" selected>中文歌词</option>
                <option value="en">英文歌词</option>
                <option value="auto">自动识别语种</option>
              </select>
              <select id="mus-img-vocal" aria-label="人声偏好">
                <option value="auto" selected>人声：AI 自动匹配</option>
                <option value="female">女声演唱</option>
                <option value="male">男声演唱</option>
                <option value="duet">男女对唱</option>
                <option value="instrumental">纯音乐（无人声）</option>
              </select>
              <button type="button" id="mus-img-compose-btn" class="btn btn-sm">✨ AI 看图谱词曲（先预览微调）</button>
              <button type="button" id="mus-img-oneshot-btn" class="btn btn-primary btn-sm">🎶 一键图生歌曲</button>
            </div>
            <div id="mus-img-summary-box" class="music-img-summary hidden"></div>
          </div>

          <div id="mus-sec-mtv" class="music-section-box hidden">
            <div class="music-section-head">
              <span class="music-section-title">🎬 AI 音乐 MTV 导演工坊（MiniMax-H3）</span>
              <button type="button" id="mus-mtv-refresh-songs-btn" class="btn btn-sm">刷新歌曲列表</button>
            </div>
            <div style="font-size:11.5px;color:var(--text-muted)">结合已创作歌曲与 MiniMax-H3 文生/图生视频，经 CPU FFmpeg 无损合成为完整 MTV MP4。</div>
            <div class="stack" style="gap:6px">
              <label for="mus-mtv-song">选择配乐歌曲（来自本台创作 / 作品画廊）</label>
              <div class="row" style="gap:6px;align-items:center">
                <select id="mus-mtv-song" style="flex:1;min-width:160px"><option value="">正在加载已创作歌曲…</option></select>
                <button type="button" id="mus-mtv-song-play-btn" class="btn btn-sm hidden" title="试听当前选中的配乐歌曲">▶ 试听播放</button>
              </div>
              <audio id="mus-mtv-song-audio" class="music-audio-player hidden" controls preload="metadata"></audio>
              <div id="mus-mtv-song-meta" class="music-mtv-meta-badge hidden"></div>
            </div>
            <div>
              <label for="mus-mtv-lyrics">歌曲歌词（选中歌曲自动带入；上传本地音频时可手动粘贴，用于逐段生成对应画面）</label>
              <textarea id="mus-mtv-lyrics" rows="4" placeholder="选择上方已创作歌曲后将自动加载完整分段歌词，如 [verse] / [chorus] ..."></textarea>
            </div>
            <div>
              <label for="mus-mtv-audio-file">或上传本地歌曲音频（选填，优先使用本地上传）</label>
              <input id="mus-mtv-audio-file" type="file" accept=".mp3,.wav,.flac,.m4a,audio/*" />
            </div>
            <div class="row" style="justify-content:space-between;align-items:center;flex-wrap:wrap;gap:8px;padding:6px 9px;border-radius:8px;background:var(--bg-card);border:1px solid var(--border)">
              <label class="prompt-expand-toggle"><input id="mus-mtv-auto-lyrics" type="checkbox" checked /><span>🪄 勾选后选歌/传音频时自动读取或 Whisper 识别歌词、测算时长并完成分段与提示词</span></label>
              <button type="button" id="mus-mtv-asr-btn" class="btn btn-sm">🎙️ 从音频 Whisper 提取歌词</button>
            </div>
            <div class="field-grid">
              <div>
                <label for="mus-mtv-mode">MiniMax-H3 视频模式</label>
                <select id="mus-mtv-mode">
                  <option value="t2va">T2VA · 文生视频（纯分镜出片）</option>
                  <option value="fl2va">FL2VA · 图生视频（上传图或 Z-Image 自动生图）</option>
                  <option value="ref2va">Ref2VA · 主角一致参考生视频</option>
                </select>
              </div>
              <div>
                <label for="mus-mtv-clips">MTV 分镜段数（AI 自动决定最佳段数）</label>
                <select id="mus-mtv-clips">
                  <option value="0" selected>由 AI 根据全曲时长与歌词自动决定（不重复播放，推荐）</option>
                  <option value="2">2 段精华镜头</option>
                  <option value="4">4 段四幕叙事</option>
                  <option value="6">6 段完整结构</option>
                  <option value="8">8 段多幕长镜头</option>
                  <option value="10">10 段长篇叙事</option>
                  <option value="12">12 段整曲覆盖（~3 分钟）</option>
                  <option value="16">16 段长歌覆盖（~4 分钟）</option>
                  <option value="20">20 段超长覆盖（~5 分钟）</option>
                  <option value="24">24 段极限全覆盖（~6 分钟）</option>
                </select>
              </div>
              <div>
                <label for="mus-mtv-clip-dur">单镜基准时长</label>
                <select id="mus-mtv-clip-dur">
                  <option value="5">5 秒 / 镜</option>
                  <option value="10">10 秒 / 镜</option>
                  <option value="15" selected>15 秒 / 镜（单镜最长，全曲省时）</option>
                </select>
              </div>
              <div>
                <label for="mus-mtv-ratio">MTV 画面比例</label>
                <select id="mus-mtv-ratio">
                  <option value="16:9">16:9 横屏 MV</option>
                  <option value="9:16">9:16 竖屏短视频</option>
                  <option value="1:1">1:1 方形封面 MV</option>
                </select>
              </div>
              <div>
                <label for="mus-mtv-dur-mode">歌曲时长匹配</label>
                <select id="mus-mtv-dur-mode">
                  <option value="full_song" selected>铺满整首歌曲（AI 规划独立片段，不重复拼接）</option>
                  <option value="match_video">匹配当前生成视频总长（高潮精华版）</option>
                </select>
              </div>
              <div>
                <label for="mus-mtv-trans">镜头转场效果</label>
                <select id="mus-mtv-trans">
                  <option value="crossfade" selected>画面融合叠化（电影级真交叠转场，推荐）</option>
                  <option value="fade_black">黑场渐入渐出（经典 MV）</option>
                  <option value="fade_white">白场闪白过渡（节奏鼓点切镜）</option>
                  <option value="none">硬切节奏切换</option>
                </select>
              </div>
            </div>
            <div id="mus-mtv-ref-wrap" class="hidden stack">
              <div class="music-label-row">
                <label for="mus-mtv-refs">参考图上传或从画廊选择（1~2 张，图生视频模式） <span class="upload-spec-hint" id="mus-mtv-ref-count">0 / 2</span></label>
                <label class="prompt-expand-toggle"><input id="mus-mtv-auto-kf" type="checkbox" checked /><span>✨ 未传图时自动用 Z-Image-Turbo 绘制关键帧</span></label>
              </div>
              <div class="row" style="gap:8px;flex-wrap:wrap;align-items:center">
                <input id="mus-mtv-refs" type="file" accept="image/png,image/jpeg,image/webp" multiple style="flex:1;min-width:180px" />
                <button type="button" id="mus-mtv-pick-gallery-btn" class="btn btn-sm">🖼️ 从作品画廊选择</button>
              </div>
              <div id="mus-mtv-ref-thumbs" class="thumb-list"></div>
            </div>
            <div class="row" style="justify-content:space-between;flex-wrap:wrap;gap:8px">
              <label class="prompt-expand-toggle"><input id="mus-mtv-cover-full" type="checkbox" checked /><span>🎬 整首独立镜头全覆盖（不循环，按歌词自动拆为全曲分段）</span></label>
              <label class="prompt-expand-toggle"><input id="mus-mtv-burn-lyrics" type="checkbox" checked /><span>🔤 自动烧录同步歌词字幕（CPU）</span></label>
              <label class="prompt-expand-toggle"><input id="mus-mtv-anti-liq" type="checkbox" /><span>🛡️ 防液化高画质（耗时增加）</span></label>
              <label class="prompt-expand-toggle" title="使用 Demucs 分离演唱人声，并结合 Qwen3.8 主唱近景分镜与 CPU AI 对口型模型逐帧对齐歌手唇形"><input id="mus-mtv-lip-sync" type="checkbox" /><span>👄 AI 对口型（人声唇形同步，主唱近景更佳）</span></label>
            </div>
            <div id="mus-mtv-substyle-wrap">
              <label>🎨 MTV 字幕艺术字风格（所见即所得，含毛笔 / 霓虹 / 鎏金 / 朱砂等 10 款视觉样式）</label>
              <div id="mus-mtv-sub-picker" class="substyle-picker"></div>
            </div>
            <div id="mus-mtv-turbo-wrap" class="hidden">
              <label for="mus-mtv-turbo">Turbo LoRA 加速（仅图生视频）</label>
              <select id="mus-mtv-turbo">
                <option value="none">关闭（21 步标准高画质）</option>
                <option value="fl2v_4step">FL2V Turbo 4 步加速（约快 3×）</option>
                <option value="ref2v_8step">Ref2V Turbo 8 步加速</option>
              </select>
            </div>
            <div class="stack" style="gap:7px">
              <div class="music-label-row">
                <label>AI 叙事场景分段提示词（无需逐句切碎，由 AI 按全曲情感节奏自主决定场景数，最高 24 镜）</label>
                <div class="row" style="gap:6px;flex-wrap:wrap">
                  <button type="button" id="mus-mtv-sb-btn" class="btn btn-sm btn-primary">🎼 根据所选歌曲歌词生成分段提示词</button>
                  <button type="button" id="mus-mtv-add-seg-btn" class="btn btn-sm">+ 新增一段</button>
                </div>
              </div>
              <div id="mus-mtv-seg-summary" class="music-mtv-seg-summary hidden"></div>
              <div id="mus-mtv-seg-list" class="music-mtv-seg-list"></div>
              <div id="mus-mtv-seg-empty" style="font-size:11.5px;color:var(--text-muted);padding:6px 8px;border:1px dashed var(--border);border-radius:7px">暂未生成分镜段落。请先点击「🎼 根据所选歌曲歌词生成分段提示词」逐段预览与微调；若直接提交，后端也会自动按歌词规划全曲镜头。</div>
            </div>
          </div>

          <div id="mus-sec-cover" class="music-section-box hidden">
            <div class="music-section-head">
              <span class="music-section-title">🎧 参考音频翻唱 / 转谱（SheetSage2）</span>
              <span class="upload-spec-hint">支持 .mp3 / .wav / .flac / .m4a</span>
            </div>
            <div id="mus-dropzone" class="music-dropzone" tabindex="0" role="button" aria-label="点击或拖拽上传参考音频">
              <input id="mus-audio-input" type="file" accept=".mp3,.wav,.flac,.m4a,audio/*" class="hidden" />
              <div class="music-dropzone-text" id="mus-dropzone-label">点击选择或拖拽参考音频到此区域</div>
              <div class="music-dropzone-sub">SheetSage2 将提取原曲旋律/和弦为 ABC 乐谱并自动回填，随后可改写风格与歌词一键翻唱</div>
            </div>
            <div id="mus-ref-preview" class="hidden stack">
              <div class="row" style="justify-content:space-between">
                <span id="mus-ref-meta" style="font-size:12px;color:var(--text-muted)"></span>
                <button type="button" id="mus-ref-clear-btn" class="btn btn-sm">移除音频</button>
              </div>
              <audio id="mus-ref-audio" class="music-audio-player" controls preload="metadata"></audio>
              <button type="button" id="mus-transcribe-btn" class="btn btn-primary btn-sm">🎼 SheetSage2 智能转谱</button>
            </div>
            <div id="mus-transcribe-info" class="music-transcribe-meta hidden"></div>
          </div>

          <div id="mus-sec-create" class="music-section-box">
            <div class="music-section-head">
              <span class="music-section-title">🎵 风格提示词与分段歌词</span>
              <span style="font-size:11.5px;color:var(--text-muted)">支持 AI 主题自动生成或手动填写</span>
            </div>
            <div class="music-ai-box">
              <div class="music-section-head">
                <span style="font-size:12px;font-weight:600;color:var(--text)">✨ AI 灵感作曲助手（Qwen3.8-27B）</span>
                <span style="font-size:11px;color:var(--text-muted)">根据主题自动生成专业曲风标签与分段歌词</span>
              </div>
              <input id="mus-ai-theme" type="text" placeholder="输入一句歌曲主题或故事（如：一个女人心灰意冷离开这座城市）；留空时自动读取下方描述" />
              <div class="music-ai-bar">
                <select id="mus-ai-lang" aria-label="歌词语种">
                  <option value="auto">自动识别语种</option>
                  <option value="zh">中文歌词</option>
                  <option value="en">英文歌词</option>
                </select>
                <button type="button" id="mus-ai-both-btn" class="btn btn-primary btn-sm">✨ AI 一键生成风格与歌词</button>
                <button type="button" id="mus-ai-undo-btn" class="btn btn-sm hidden">↩️ 撤销填充</button>
              </div>
            </div>
            <div>
              <div class="music-label-row">
                <label for="mus-style">风格提示词 (Style Prompt)</label>
                <button type="button" id="mus-ai-style-btn" class="btn btn-sm">✨ AI 生成/润色风格</button>
              </div>
              <textarea id="mus-style" rows="2" placeholder="例如：cinematic mandopop ballad, warm piano and strings, expressive female vocal, 86 bpm" required></textarea>
              <div class="music-preset-bar">
                <span style="font-size:11.5px;color:var(--text-muted)">一键示例：</span>${presetHTML}
              </div>
            </div>
            <div>
              <div class="music-label-row">
                <label for="mus-lyrics">分段歌词编辑器 (Lyrics)</label>
                <button type="button" id="mus-ai-lyrics-btn" class="btn btn-sm">✨ AI 写分段歌词</button>
              </div>
              <textarea id="mus-lyrics" rows="6" placeholder="[verse]\n在此输入主歌歌词...\n\n[chorus]\n在此输入副歌歌词..." required></textarea>
              <div class="music-tag-bar">
                <span style="font-size:11.5px;color:var(--text-muted)">快捷段落：</span>${tagHTML}
              </div>
            </div>
            <div class="field-grid">
              <div>
                <label for="mus-cot">乐谱规划模式 (CoT)</label>
                <select id="mus-cot">
                  <option value="full">full · 旋律 + 和弦规划（推荐）</option>
                  <option value="melody">melody · 仅旋律规划</option>
                  <option value="off">off · 直出不规划乐谱</option>
                </select>
              </div>
              <div>
                <label for="mus-format">输出音频格式</label>
                <select id="mus-format">
                  <option value="flac">FLAC · 48 kHz 无损（推荐）</option>
                  <option value="wav">WAV · 无压缩母带</option>
                  <option value="mp3">MP3 · 轻量高音质</option>
                </select>
              </div>
            </div>
            <details style="font-size:12px">
              <summary style="cursor:pointer;color:var(--text-muted)">高级采样参数（选填）</summary>
              <div class="field-grid" style="margin-top:8px">
                <div><label for="mus-seed">随机种子 Seed</label><input id="mus-seed" type="number" placeholder="留空随机" /></div>
                <div><label for="mus-cfg">CFG Scale</label><input id="mus-cfg" type="number" step="0.1" min="0.5" max="10" value="1.5" /></div>
                <div><label for="mus-temp">Temperature</label><input id="mus-temp" type="number" step="0.05" min="0.1" max="2.0" value="1.0" /></div>
                <div><label for="mus-topp">Top-p</label><input id="mus-topp" type="number" step="0.01" min="0.1" max="1.0" value="0.93" /></div>
                <div style="grid-column:1 / -1"><label for="mus-max-tokens">Max New Tokens（选填，留空默认）</label><input id="mus-max-tokens" type="number" min="256" max="8192" step="128" placeholder="留空使用服务端默认长度" /></div>
              </div>
            </details>
          </div>

          <div id="mus-sec-abc" class="music-section-box">
            <div class="music-section-head">
              <span class="music-section-title">🎼 白盒 ABC 乐谱编辑（两步作曲 / 翻唱联动）</span>
              <button type="button" id="mus-plan-btn" class="btn btn-sm">✨ 先生成 ABC 乐谱</button>
            </div>
            <textarea id="mus-abc" class="music-abc-editor" rows="6" placeholder="点击「先生成 ABC 乐谱」或使用「SheetSage2 智能转谱」自动填充；亦可手工编辑 ABC 乐谱后再渲染 48 kHz 成品..."></textarea>
            <div class="row" style="justify-content:space-between">
              <label class="prompt-expand-toggle"><input id="mus-use-abc" type="checkbox" /><span>渲染时使用上方 ABC 乐谱</span></label>
              <div class="row" style="gap:6px">
                <button type="button" id="mus-abc-copy-btn" class="btn btn-sm">复制乐谱</button>
                <button type="button" id="mus-abc-dl-btn" class="btn btn-sm">下载 .abc</button>
                <button type="button" id="mus-abc-clear-btn" class="btn btn-sm">清空乐谱</button>
              </div>
            </div>
            <div id="mus-abc-status" style="font-size:11.5px;color:var(--text-muted)"></div>
          </div>

          <div id="mus-sec-voice" class="music-voice-box">
            <div class="music-section-head">
              <span class="music-section-title">🎙️ 自定义演唱声音（1~5 全流程通用 · 歌曲与 MTV 均生效）</span>
              <div class="vc-mode-tabs" role="tablist">
                <button type="button" class="vc-mode-btn active" data-mus-vc-mode="none">默认 AI 原声</button>
                <button type="button" class="vc-mode-btn" data-mus-vc-mode="library">🎙️ 系统已有声纹</button>
                <button type="button" class="vc-mode-btn" data-mus-vc-mode="upload">📤 上传声音文件</button>
              </div>
            </div>
            <div id="mus-vc-none-hint" style="font-size:11.5px;color:var(--text-muted)">当前使用模型原生演唱音色；如需使用自己的声音或他人音色演唱，请切换至「系统已有声纹」或「上传声音文件」。</div>
            <div id="mus-vc-lib-pane" class="stack hidden">
              <div class="row" style="gap:6px">
                <select id="mus-voice-select" style="flex:1;min-width:160px"><option value="">请选择系统已学习声纹…</option></select>
                <button type="button" id="mus-voice-refresh-btn" class="btn btn-sm">刷新声纹库</button>
                <button type="button" id="mus-voice-listen-btn" class="btn btn-sm hidden">🔊 试听</button>
                <button type="button" id="mus-voice-del-btn" class="btn btn-danger btn-sm hidden">删除</button>
              </div>
              <audio id="mus-voice-audio" class="music-audio-player hidden" controls preload="metadata"></audio>
            </div>
            <div id="mus-vc-upload-pane" class="stack hidden">
              <div style="font-size:11.5px;color:var(--text-muted)">选择一段清唱或带伴奏人声音频，生成歌曲或 MTV 时将自动去伴奏、学习 192 维声纹并替换演唱声音：</div>
              <div class="row" style="gap:6px;flex-wrap:wrap">
                <input id="mus-voice-name" type="text" placeholder="声纹名称（如：林先生的嗓音）" style="flex:1;min-width:120px" />
                <input id="mus-voice-file" type="file" accept=".mp3,.wav,.flac,.m4a,.ogg,audio/*" style="flex:1;min-width:150px" />
                <button type="button" id="mus-voice-learn-btn" class="btn btn-sm">🧠 预先学习并入库</button>
              </div>
              <label class="prompt-expand-toggle"><input id="mus-voice-save" type="checkbox" checked /><span>💾 生成时同时保存到系统声纹库以便后续复用</span></label>
            </div>
            <label id="mus-vc-pitch-wrap" class="prompt-expand-toggle hidden"><input id="mus-voice-auto-pitch" type="checkbox" checked /><span>🎚️ 自动音域适配移调（推荐，跨男女音高自动保真不破音）</span></label>
          </div>

          <div id="mus-sec-auto-mtv" class="music-auto-mtv-box">
            <label class="prompt-expand-toggle" style="font-weight:600">
              <input id="mus-auto-mtv" type="checkbox" />
              <span>🎬 直接生成 MV（歌曲创作完成后自动交由 MiniMax-H3 合成整首 MV MP4）</span>
            </label>
            <div id="mus-auto-mtv-opts" class="music-auto-mtv-opts hidden">
              <div class="field-grid">
                <div>
                  <label for="mus-auto-mtv-mode">MV 视频模式</label>
                  <select id="mus-auto-mtv-mode">
                    <option value="t2va">T2VA · 文生视频（纯分镜出片）</option>
                    <option value="fl2va">FL2VA · 图生视频（4 步 Turbo · 优先用已选图或 AI 生帧）</option>
                    <option value="ref2va">Ref2VA · 主角一致参考（8 步 Turbo）</option>
                  </select>
                </div>
                <div>
                  <label for="mus-auto-mtv-ratio">MV 画面比例</label>
                  <select id="mus-auto-mtv-ratio">
                    <option value="16:9">16:9 横屏 MV</option>
                    <option value="9:16">9:16 竖屏短视频</option>
                    <option value="1:1">1:1 方形封面 MV</option>
                  </select>
                </div>
                <div>
                  <label for="mus-auto-mtv-trans">镜头转场效果</label>
                  <select id="mus-auto-mtv-trans">
                    <option value="crossfade" selected>画面融合叠化（推荐）</option>
                    <option value="fade_black">黑场渐入渐出</option>
                    <option value="fade_white">白场闪白过渡</option>
                    <option value="none">硬切节奏切换</option>
                  </select>
                </div>
                <div>
                  <label for="mus-auto-mtv-substyle">MV 字幕艺术字风格</label>
                  <select id="mus-auto-mtv-substyle">${subStyleOptHTML}</select>
                </div>
              </div>
              <div class="row" style="justify-content:space-between;flex-wrap:wrap;gap:8px">
                <label class="prompt-expand-toggle"><input id="mus-auto-mtv-cover-full" type="checkbox" checked /><span>🎬 整首独立镜头全覆盖</span></label>
                <label class="prompt-expand-toggle"><input id="mus-auto-mtv-burn-lyrics" type="checkbox" checked /><span>🔤 自动烧录同步歌词字幕</span></label>
                <label class="prompt-expand-toggle"><input id="mus-auto-mtv-anti-liq" type="checkbox" /><span>🛡️ 防液化高画质（耗时增加）</span></label>
                <label class="prompt-expand-toggle" title="分离人声并引导主唱正面演唱镜头逐帧同步唇形"><input id="mus-auto-mtv-lip-sync" type="checkbox" /><span>👄 AI 对口型</span></label>
              </div>
              <div id="mus-auto-mtv-hint" class="music-auto-mtv-hint"></div>
            </div>
          </div>

          <div id="mus-song-submit-row" class="row" style="gap:8px">
            <button type="submit" class="btn btn-primary" id="mus-submit-btn" style="flex:1">🎶 开始创作歌曲</button>
            <button type="button" class="btn" id="mus-render-abc-btn">按当前乐谱渲染成品</button>
          </div>
          <button type="button" id="mus-mtv-submit-btn" class="btn btn-primary btn-full hidden">🎬 按以上分段提示词生成整首 MTV（YuE2 + MiniMax-H3）</button>
        </form>

        <div class="card stack scroll-y">
          <div class="row" style="justify-content:space-between">
            <h3 style="margin:0">音乐任务队列 & 成品试听</h3>
            <div class="row" style="gap:6px">
              <button type="button" id="mus-gallery-btn" class="btn btn-sm">打开作品画廊</button>
              <button type="button" id="mus-clear-btn" class="btn btn-sm">清空已结束</button>
              <button type="button" id="mus-refresh-btn" class="btn btn-sm">刷新队列</button>
            </div>
          </div>
          <div id="mus-task-list" class="stack"></div>
        </div>
      </div>`;
    bindEvents();
  }

  function focusWorkflow(wf) {
    activeWorkflow = wf;
    $("#tab-music").querySelectorAll(".music-wf-btn").forEach(btn => {
      btn.classList.toggle("active", btn.dataset.wf === wf);
    });
    const imgSec = $("#mus-sec-img2song");
    const coverSec = $("#mus-sec-cover");
    const abcSec = $("#mus-sec-abc");
    const createSec = $("#mus-sec-create");
    const mtvSec = $("#mus-sec-mtv");
    const autoMtvSec = $("#mus-sec-auto-mtv");
    const songSubmitRow = $("#mus-song-submit-row");
    const mtvSubmitBtn = $("#mus-mtv-submit-btn");
    const isMtv = wf === "mtv";
    const showAutoMtv = wf === "create" || wf === "img2song";
    if (imgSec) imgSec.classList.toggle("hidden", wf !== "img2song");
    if (coverSec) coverSec.classList.toggle("hidden", wf !== "cover");
    if (mtvSec) mtvSec.classList.toggle("hidden", !isMtv);
    if (createSec) createSec.classList.toggle("hidden", isMtv);
    if (abcSec) abcSec.classList.toggle("hidden", isMtv || wf === "img2song");
    if (autoMtvSec) autoMtvSec.classList.toggle("hidden", !showAutoMtv);
    if (songSubmitRow) songSubmitRow.classList.toggle("hidden", isMtv);
    if (mtvSubmitBtn) mtvSubmitBtn.classList.toggle("hidden", !isMtv);
    if (!autoMtvModeTouched && $("#mus-auto-mtv-mode")) {
      $("#mus-auto-mtv-mode").value = wf === "img2song" ? "fl2va" : "t2va";
    }
    syncAutoMtvUI();
    if (!isMtv) {
      const mtvAud = $("#mus-mtv-song-audio");
      if (mtvAud) { try { mtvAud.pause(); } catch (_) {} }
    }
    if (isMtv) {
      loadMtvSongs();
      mtvSec?.scrollIntoView({ behavior: "smooth", block: "nearest" });
    } else if (wf === "img2song" && imgSec) {
      imgSec.scrollIntoView({ behavior: "smooth", block: "nearest" });
    } else if (wf === "abc" && abcSec) {
      abcSec.scrollIntoView({ behavior: "smooth", block: "nearest" });
      $("#mus-abc")?.focus();
    } else if (wf === "cover" && coverSec) {
      coverSec.scrollIntoView({ behavior: "smooth", block: "nearest" });
    } else if (wf === "create" && createSec) {
      createSec.scrollIntoView({ behavior: "smooth", block: "nearest" });
    }
  }

  function applyPreset(idx) {
    const p = STYLE_PRESETS[idx];
    if (!p) return;
    $("#mus-style").value = p.style;
    $("#mus-lyrics").value = p.lyrics;
    toast(`已载入示例预设：${p.label}`, "ok");
  }

  function setRefAudioFile(file) {
    if (!file) return;
    const isAudio = (file.type && file.type.startsWith("audio/")) || ALLOWED_AUDIO_EXT.test(file.name || "");
    if (!isAudio) {
      toast("仅支持 .mp3 / .wav / .flac / .m4a 音频文件", "err");
      return;
    }
    if (refAudioPreviewUrl) URL.revokeObjectURL(refAudioPreviewUrl);
    refAudioFile = file;
    refAudioPreviewUrl = URL.createObjectURL(file);
    $("#mus-ref-audio").src = refAudioPreviewUrl;
    $("#mus-ref-meta").textContent = `${file.name} (${formatBytes(file.size)})`;
    $("#mus-ref-preview").classList.remove("hidden");
    $("#mus-dropzone-label").textContent = `已选择：${file.name}（点击或拖拽可替换）`;
    $("#mus-transcribe-info").classList.add("hidden");
    $("#mus-transcribe-info").innerHTML = "";
  }

  function clearRefAudio() {
    if (refAudioPreviewUrl) URL.revokeObjectURL(refAudioPreviewUrl);
    refAudioPreviewUrl = "";
    refAudioFile = null;
    const aud = $("#mus-ref-audio");
    if (aud) { try { aud.pause(); } catch (_) {} aud.removeAttribute("src"); aud.load(); }
    $("#mus-audio-input").value = "";
    $("#mus-ref-preview").classList.add("hidden");
    $("#mus-dropzone-label").textContent = "点击选择或拖拽参考音频到此区域";
    $("#mus-transcribe-info").classList.add("hidden");
    $("#mus-transcribe-info").innerHTML = "";
  }

  function collectAdvancedParams() {
    const out = {};
    const seedRaw = $("#mus-seed").value.trim();
    if (seedRaw !== "") {
      const s = Number.parseInt(seedRaw, 10);
      if (Number.isFinite(s)) out.seed = s;
    }
    const cfgRaw = $("#mus-cfg").value.trim();
    if (cfgRaw !== "") {
      const v = Number.parseFloat(cfgRaw);
      if (Number.isFinite(v)) out.cfg_scale = v;
    }
    const tempRaw = $("#mus-temp").value.trim();
    if (tempRaw !== "") {
      const v = Number.parseFloat(tempRaw);
      if (Number.isFinite(v)) out.temperature = v;
    }
    const toppRaw = $("#mus-topp").value.trim();
    if (toppRaw !== "") {
      const v = Number.parseFloat(toppRaw);
      if (Number.isFinite(v)) out.top_p = v;
    }
    const maxTokRaw = $("#mus-max-tokens").value.trim();
    if (maxTokRaw !== "") {
      const v = Number.parseInt(maxTokRaw, 10);
      if (Number.isFinite(v) && v > 0) out.max_new_tokens = v;
    }
    return out;
  }

  function bindEvents() {
    $("#tab-music").querySelectorAll(".music-wf-btn").forEach(btn => {
      btn.addEventListener("click", () => focusWorkflow(btn.dataset.wf));
    });
    $("#tab-music").querySelectorAll(".mus-preset").forEach(btn => {
      btn.addEventListener("click", () => applyPreset(Number(btn.dataset.idx)));
    });
    $("#tab-music").querySelectorAll(".mus-tag").forEach(btn => {
      btn.addEventListener("click", () => insertAtCursor($("#mus-lyrics"), btn.dataset.tag));
    });

    const dz = $("#mus-dropzone");
    const fileInput = $("#mus-audio-input");
    dz.addEventListener("click", () => fileInput.click());
    dz.addEventListener("keydown", e => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); fileInput.click(); } });
    dz.addEventListener("dragover", e => { e.preventDefault(); dz.classList.add("is-dragover"); });
    dz.addEventListener("dragleave", () => dz.classList.remove("is-dragover"));
    dz.addEventListener("drop", e => {
      e.preventDefault();
      dz.classList.remove("is-dragover");
      const f = e.dataTransfer?.files?.[0];
      if (f) setRefAudioFile(f);
    });
    fileInput.addEventListener("change", e => {
      const f = e.target.files?.[0];
      if (f) setRefAudioFile(f);
    });
    $("#mus-ref-clear-btn").addEventListener("click", clearRefAudio);
    $("#mus-transcribe-btn").addEventListener("click", handleTranscribe);
    $("#mus-ai-both-btn").addEventListener("click", e => composeMusicWithAI("both", e.currentTarget));
    $("#mus-ai-style-btn").addEventListener("click", e => composeMusicWithAI("style", e.currentTarget));
    $("#mus-ai-lyrics-btn").addEventListener("click", e => composeMusicWithAI("lyrics", e.currentTarget));
    $("#mus-ai-undo-btn").addEventListener("click", undoAiDraft);
    $("#mus-ai-theme").addEventListener("keydown", e => {
      if (e.key === "Enter") {
        e.preventDefault();
        composeMusicWithAI("both", $("#mus-ai-both-btn"));
      }
    });
    $("#mus-plan-btn").addEventListener("click", handlePlanAbc);
    $("#mus-abc-copy-btn").addEventListener("click", () => copyText($("#mus-abc").value, "ABC 乐谱"));
    $("#mus-abc-dl-btn").addEventListener("click", () => downloadTextFile($("#mus-abc").value, `yue2_score_${Date.now()}.abc`));
    $("#mus-abc-clear-btn").addEventListener("click", () => {
      $("#mus-abc").value = "";
      $("#mus-use-abc").checked = false;
      $("#mus-abc-status").textContent = "";
      toast("已清空 ABC 乐谱", "ok");
    });
    $("#mus-abc").addEventListener("input", () => {
      if ($("#mus-abc").value.trim()) $("#mus-use-abc").checked = true;
    });
    $("#mus-form").addEventListener("submit", e => { e.preventDefault(); submitMusicTask(null); });
    $("#mus-render-abc-btn").addEventListener("click", () => submitMusicTask(true));
    $("#mus-gallery-btn").addEventListener("click", () => window.location.assign("/gallery?type=music"));
    $("#mus-refresh-btn").addEventListener("click", loadTasks);
    $("#mus-clear-btn").addEventListener("click", clearFinishedTasks);
    $("#mus-mtv-refresh-songs-btn").addEventListener("click", () => loadMtvSongs());
    $("#mus-mtv-song").addEventListener("change", () => onSelectMtvSong(true));
    $("#mus-mtv-song-play-btn").addEventListener("click", toggleMtvSongPreview);
    const mtvSongAudio = $("#mus-mtv-song-audio");
    mtvSongAudio.addEventListener("play", syncMtvPlayButtonUI);
    mtvSongAudio.addEventListener("pause", syncMtvPlayButtonUI);
    mtvSongAudio.addEventListener("ended", syncMtvPlayButtonUI);
    $("#mus-mtv-audio-file").addEventListener("change", onSelectMtvLocalAudio);
    $("#mus-mtv-auto-lyrics").addEventListener("change", () => {
      if ($("#mus-mtv-auto-lyrics").checked) autoCompleteMtvFromAudio();
    });
    $("#mus-mtv-asr-btn").addEventListener("click", () => extractMtvLyricsFromAudio(true, true));
    $("#mus-mtv-mode").addEventListener("change", syncMtvModeUI);
    $("#mus-mtv-clips").addEventListener("change", updateMtvSegSummary);
    $("#mus-mtv-clip-dur").addEventListener("change", updateMtvSegSummary);
    $("#mus-mtv-cover-full").addEventListener("change", updateMtvSegSummary);
    $("#mus-mtv-trans").addEventListener("change", updateMtvSegSummary);
    $("#mus-mtv-refs").addEventListener("change", onSelectMtvRefs);
    $("#mus-mtv-pick-gallery-btn").addEventListener("click", openMtvGalleryPicker);
    $("#mus-mtv-sb-btn").addEventListener("click", handleMtvStoryboard);
    $("#mus-mtv-add-seg-btn").addEventListener("click", () => {
      if (mtvSegments.length >= 24) { toast("单次 MTV 最多支持 24 段镜头", "err"); return; }
      const d = Number.parseFloat($("#mus-mtv-clip-dur")?.value) || 15;
      mtvSegments.push({ section: `[scene ${mtvSegments.length + 1}]`, lyric_excerpt: "", duration: Math.min(15, Math.max(4, d)), prompt: "" });
      renderMtvSegments();
    });
    $("#mus-mtv-submit-btn").addEventListener("click", submitMTVTask);
    $("#mus-voice-refresh-btn").addEventListener("click", () => loadVoices());
    $("#mus-voice-select").addEventListener("change", syncVoiceUI);
    $("#mus-voice-learn-btn").addEventListener("click", learnVoiceProfile);
    $("#mus-voice-listen-btn").addEventListener("click", playVoiceSample);
    $("#mus-voice-del-btn").addEventListener("click", deleteSelectedVoice);
    $("#tab-music").querySelectorAll("[data-mus-vc-mode]").forEach(btn => {
      btn.addEventListener("click", () => switchMusicVoiceMode(btn.dataset.musVcMode));
    });
    $("#mus-mtv-burn-lyrics").addEventListener("change", () => {
      $("#mus-mtv-substyle-wrap")?.classList.toggle("hidden", !$("#mus-mtv-burn-lyrics").checked);
    });
    const imgDz = $("#mus-img-dropzone");
    const imgInput = $("#mus-img-files");
    imgDz.addEventListener("click", () => imgInput.click());
    imgDz.addEventListener("keydown", e => { if (e.key === "Enter" || e.key === " ") { e.preventDefault(); imgInput.click(); } });
    imgDz.addEventListener("dragover", e => { e.preventDefault(); imgDz.classList.add("is-dragover"); });
    imgDz.addEventListener("dragleave", () => imgDz.classList.remove("is-dragover"));
    imgDz.addEventListener("drop", e => {
      e.preventDefault();
      imgDz.classList.remove("is-dragover");
      if (e.dataTransfer?.files?.length) addImg2SongLocalFiles(e.dataTransfer.files);
    });
    $("#mus-img-pick-btn").addEventListener("click", () => imgInput.click());
    imgInput.addEventListener("change", e => {
      if (e.target.files?.length) addImg2SongLocalFiles(e.target.files);
      imgInput.value = "";
    });
    $("#mus-img-gallery-btn").addEventListener("click", openImg2SongGalleryPicker);
    $("#mus-img-clear-btn").addEventListener("click", clearImg2SongFiles);
    $("#mus-img-compose-btn").addEventListener("click", () => composeSongFromImages(false));
    $("#mus-img-oneshot-btn").addEventListener("click", () => composeSongFromImages(true));
    $("#mus-img-hint").addEventListener("keydown", e => {
      if (e.key === "Enter") { e.preventDefault(); composeSongFromImages(false); }
    });
    $("#mus-auto-mtv").addEventListener("change", syncAutoMtvUI);
    $("#mus-auto-mtv-mode").addEventListener("change", () => { autoMtvModeTouched = true; syncAutoMtvUI(); });
    $("#mus-auto-mtv-burn-lyrics").addEventListener("change", syncAutoMtvUI);
    renderSubStylePicker();
    switchMusicVoiceMode("none");
    syncMtvModeUI();
    syncAutoMtvUI();
  }

  function renderSubStylePicker() {
    const host = $("#mus-mtv-sub-picker");
    if (!host) return;
    const cur = SUBTITLE_STYLES.find(s => s.id === mtvSubtitleStyle) || SUBTITLE_STYLES[0];
    host.innerHTML = `
      <button type="button" class="substyle-trigger" id="mus-substyle-btn" aria-expanded="false">
        <span class="substyle-demo substyle-demo-${esc(cur.id)}">霓虹在街道融化</span>
        <span class="substyle-meta">${esc(cur.name)} · ${esc(cur.desc)} ▾</span>
      </button>
      <div class="substyle-menu hidden" id="mus-substyle-menu">
        ${SUBTITLE_STYLES.map(s => `
          <button type="button" class="substyle-item ${s.id === cur.id ? "active" : ""}" data-style-id="${esc(s.id)}">
            <span class="substyle-demo substyle-demo-${esc(s.id)}">霓虹在街道融化</span>
            <span class="substyle-meta">${esc(s.name)} · ${esc(s.desc)}</span>
          </button>
        `).join("")}
      </div>
    `;
    const btn = $("#mus-substyle-btn");
    const menu = $("#mus-substyle-menu");
    btn.addEventListener("click", e => {
      e.stopPropagation();
      const willOpen = menu.classList.contains("hidden");
      menu.classList.toggle("hidden", !willOpen);
      btn.setAttribute("aria-expanded", willOpen ? "true" : "false");
    });
    menu.querySelectorAll(".substyle-item").forEach(item => item.addEventListener("click", e => {
      e.stopPropagation();
      mtvSubtitleStyle = item.dataset.styleId || "classic";
      renderSubStylePicker();
    }));
    if (!host._boundDocClose) {
      document.addEventListener("click", () => {
        const m = $("#mus-substyle-menu");
        const b = $("#mus-substyle-btn");
        if (m && !m.classList.contains("hidden")) {
          m.classList.add("hidden");
          if (b) b.setAttribute("aria-expanded", "false");
        }
      });
      host._boundDocClose = true;
    }
  }

  function switchMusicVoiceMode(mode) {
    voiceSourceMode = (mode === "library" || mode === "upload") ? mode : "none";
    $("#tab-music").querySelectorAll("[data-mus-vc-mode]").forEach(b => {
      b.classList.toggle("active", b.dataset.musVcMode === voiceSourceMode);
    });
    $("#mus-vc-none-hint")?.classList.toggle("hidden", voiceSourceMode !== "none");
    $("#mus-vc-lib-pane")?.classList.toggle("hidden", voiceSourceMode !== "library");
    $("#mus-vc-upload-pane")?.classList.toggle("hidden", voiceSourceMode !== "upload");
    $("#mus-vc-pitch-wrap")?.classList.toggle("hidden", voiceSourceMode === "none");
    syncVoiceUI();
  }

  function syncVoiceUI() {
    const vid = $("#mus-voice-select")?.value || "";
    $("#mus-voice-listen-btn")?.classList.toggle("hidden", !vid || voiceSourceMode !== "library");
    $("#mus-voice-del-btn")?.classList.toggle("hidden", !vid || voiceSourceMode !== "library");
    if (!vid || voiceSourceMode !== "library") $("#mus-voice-audio")?.classList.add("hidden");
  }

  async function loadVoices(preferredId) {
    const sel = $("#mus-voice-select");
    if (!sel) return;
    const prev = preferredId !== undefined ? preferredId : sel.value;
    try {
      const resp = await apiFetch("/api/music/voices");
      if (!resp.ok) return;
      const data = await resp.json();
      const list = Array.isArray(data.voices) ? data.voices : [];
      voicesCache = list;
      if (!list.length) {
        sel.innerHTML = `<option value="">暂无已学习声纹，请切换至「📤 上传声音文件」导入</option>`;
      } else {
        sel.innerHTML = `<option value="">请选择系统已学习声纹…</option>` + list.map(v =>
          `<option value="${esc(v.id)}">🎙️ ${esc(v.name)} · ${esc(v.pitch_label || `${Math.round(v.f0_median_hz || 0)}Hz`)} (${esc((v.duration_s || 0).toFixed(1))}s)</option>`
        ).join("");
      }
      if (prev && list.some(v => v.id === prev)) {
        sel.value = prev;
        switchMusicVoiceMode("library");
      }
      syncVoiceUI();
    } catch (_) {}
  }

  function resolveMusicVoiceSelection() {
    if (voiceSourceMode === "none") return { ok: true, mode: "none" };
    const autoPitch = Boolean($("#mus-voice-auto-pitch")?.checked);
    if (voiceSourceMode === "library") {
      const vid = $("#mus-voice-select")?.value || "";
      if (!vid) { toast("请选择系统中的已有声纹，或切换至「上传声音文件」/「默认 AI 原声」", "err"); return { ok: false }; }
      const found = voicesCache.find(v => v.id === vid);
      return { ok: true, mode: "library", voiceId: vid, voiceName: found?.name || vid, autoPitch };
    }
    const vf = $("#mus-voice-file")?.files?.[0] || null;
    if (!vf) { toast("请选择要上传的自定义声音片段文件", "err"); return { ok: false }; }
    const vname = ($("#mus-voice-name")?.value || "").trim() || vf.name.replace(/\.[^.]+$/, "");
    const saveVoice = Boolean($("#mus-voice-save")?.checked);
    return { ok: true, mode: "upload", voiceFile: vf, voiceName: vname, saveVoice, autoPitch };
  }

  async function learnVoiceProfile() {
    const file = $("#mus-voice-file")?.files?.[0] || null;
    if (!file) { toast("请先选择要学习的人声音频文件（支持清唱或带伴奏歌曲）", "err"); return; }
    const name = ($("#mus-voice-name")?.value || "").trim() || file.name.replace(/\.[^.]+$/, "");
    const btn = $("#mus-voice-learn-btn");
    btn.disabled = true;
    btn.textContent = "AI 去伴奏并学习声纹中…";
    try {
      const fd = new FormData();
      fd.append("audio", file, file.name);
      fd.append("name", name);
      const resp = await apiFetch("/api/music/voices/learn", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      const v = data.voice;
      $("#mus-voice-file").value = "";
      $("#mus-voice-name").value = "";
      await loadVoices(v.id);
      toast(`声纹学习完成：「${v.name}」（${v.pitch_label || "192维"}，耗时 ${((v.elapsed_ms || 0) / 1000).toFixed(1)}s），已自动选中`, "ok");
    } catch (err) {
      toast("AI 学习声纹失败：" + err.message, "err");
    } finally {
      btn.disabled = false;
      btn.textContent = "🧠 导入并学习声纹";
    }
  }

  async function playVoiceSample() {
    const vid = $("#mus-voice-select")?.value || "";
    if (!vid) return;
    const aud = $("#mus-voice-audio");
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
    const vid = $("#mus-voice-select")?.value || "";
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

  function undoAiDraft() {
    if (!aiDraftBackup) return;
    $("#mus-style").value = aiDraftBackup.style;
    $("#mus-lyrics").value = aiDraftBackup.lyrics;
    aiDraftBackup = null;
    $("#mus-ai-undo-btn").classList.add("hidden");
    toast("已恢复 AI 生成前的风格与歌词", "ok");
  }

  async function composeMusicWithAI(target, triggerBtn) {
    const themeEl = $("#mus-ai-theme");
    const styleEl = $("#mus-style");
    const lyricsEl = $("#mus-lyrics");
    const rawTheme = themeEl.value.trim();
    const curStyle = styleEl.value.trim();
    const curLyrics = lyricsEl.value.trim();

    let effectiveTheme = rawTheme || curStyle;
    if (!effectiveTheme && target === "style" && curLyrics) {
      effectiveTheme = curLyrics.slice(0, 300);
    }
    if (!effectiveTheme) {
      toast("请先在「AI 灵感作曲助手」或「风格提示词」中输入一句创作主题", "err");
      themeEl.focus();
      return;
    }
    if (!rawTheme && curStyle) {
      themeEl.value = curStyle;
    }

    const buttons = ["#mus-ai-both-btn", "#mus-ai-style-btn", "#mus-ai-lyrics-btn"].map(s => $(s)).filter(Boolean);
    const origText = triggerBtn ? triggerBtn.textContent : "";
    buttons.forEach(b => { b.disabled = true; });
    if (triggerBtn) triggerBtn.textContent = "Qwen3.8 生成中…";

    try {
      const resp = await apiFetch("/api/music/compose-prompt", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          theme: effectiveTheme,
          target,
          lang: $("#mus-ai-lang").value || "auto",
          style: curStyle,
          lyrics: curLyrics,
        }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);

      aiDraftBackup = { style: curStyle, lyrics: curLyrics };
      $("#mus-ai-undo-btn").classList.remove("hidden");
      if (target !== "lyrics" && data.style) styleEl.value = data.style;
      if (target !== "style" && data.lyrics) lyricsEl.value = data.lyrics;

      const sec = ((Number(data.elapsed_ms) || 0) / 1000).toFixed(1);
      const label = target === "style" ? "风格提示词" : (target === "lyrics" ? "分段歌词" : "风格与分段歌词");
      toast(`Qwen3.8 已生成${label} (${sec}s)，可直接微调或开始创作`, "ok");
    } catch (err) {
      toast("AI 生成失败：" + err.message, "err");
    } finally {
      buttons.forEach(b => { b.disabled = false; });
      if (triggerBtn) triggerBtn.textContent = origText;
    }
  }

  function syncAutoMtvUI() {
    const chk = $("#mus-auto-mtv");
    const box = $("#mus-sec-auto-mtv");
    const opts = $("#mus-auto-mtv-opts");
    const hintEl = $("#mus-auto-mtv-hint");
    const submitBtn = $("#mus-submit-btn");
    const oneshotBtn = $("#mus-img-oneshot-btn");
    const enabled = Boolean(chk?.checked);
    box?.classList.toggle("is-enabled", enabled);
    opts?.classList.toggle("hidden", !enabled);
    const subStyleSel = $("#mus-auto-mtv-substyle");
    const burnChk = $("#mus-auto-mtv-burn-lyrics");
    if (subStyleSel && burnChk) subStyleSel.disabled = !burnChk.checked;
    if (submitBtn && !submitBtn.disabled) {
      submitBtn.textContent = enabled ? "🎶+🎬 开始创作歌曲并直接生成 MV" : "🎶 开始创作歌曲";
    }
    if (oneshotBtn && !oneshotBtn.disabled) {
      oneshotBtn.textContent = enabled ? "🎶+🎬 一键图生歌曲并生成 MV" : "🎶 一键图生歌曲";
    }
    if (!hintEl) return;
    const mode = $("#mus-auto-mtv-mode")?.value || "t2va";
    if (activeWorkflow === "img2song" && mode !== "t2va") {
      hintEl.textContent = img2SongItems.length > 0
        ? `将自动使用上方已选图片（前 ${Math.min(2, img2SongItems.length)} 张）作为 MV 视觉参考图；歌曲生成完成后由 Qwen3.8 规划分镜并交 MiniMax-H3 合成整首 MV。`
        : "当前未选择参考图片，将由 Z-Image-Turbo 按歌词自动绘制关键帧并交 MiniMax-H3 合成整首 MV。";
    } else if (mode === "t2va") {
      hintEl.textContent = "歌曲创作（含自定义声纹克隆）完成后，自动由 Qwen3.8 按全曲歌词规划镜头并交由 MiniMax-H3 文生视频合成整首 MV。";
    } else {
      hintEl.textContent = "歌曲完成后自动由 Qwen3.8 规划分镜、Z-Image-Turbo 绘制关键帧，并由 MiniMax-H3 合成整首 MV。";
    }
  }

  async function addImg2SongLocalFiles(fileList) {
    const picked = Array.from(fileList || []);
    if (!picked.length) return;
    const room = Math.max(0, 4 - img2SongItems.length);
    if (room === 0) {
      toast("图生歌曲最多支持 4 张图片（本地上传与画廊选择合计）", "err");
      return;
    }
    if (picked.length > room) {
      toast(`最多还可添加 ${room} 张图片，已自动截取前 ${room} 张`, "err");
    }
    for (const file of picked.slice(0, room)) {
      const opt = await compressImageFile(file, { maxSide: 1920, quality: 0.88 });
      img2SongItems.push({ kind: "file", file: opt.file || file, preview: opt.preview, label: file.name });
    }
    renderImg2SongThumbs();
    syncAutoMtvUI();
  }

  function openImg2SongGalleryPicker() {
    const localItems = img2SongItems.filter(it => it.kind === "file");
    const galNames = img2SongItems.filter(it => it.kind === "gallery").map(it => it.filename);
    openGalleryImagePicker({
      maxSelect: 4,
      existingFilenames: galNames,
      externalCount: localItems.length,
      title: "为图生歌曲选择作品画廊图片（最多 4 张）",
      onConfirm: picked => {
        const mapped = (picked || []).map(it => ({
          kind: "gallery",
          filename: it.filename,
          url: it.url,
          preview: it.url,
          label: it.filename,
          prompt: it.prompt || "",
        }));
        img2SongItems = [...localItems, ...mapped].slice(0, 4);
        renderImg2SongThumbs();
        syncAutoMtvUI();
        if (mapped.length) toast(`已从作品画廊选择 ${mapped.length} 张图片`, "ok");
      },
    });
  }

  function clearImg2SongFiles() {
    for (const it of img2SongItems) {
      if (it.kind === "file" && it.preview) URL.revokeObjectURL(it.preview);
    }
    img2SongItems = [];
    img2SongSceneSummary = "";
    img2SongTitle = "";
    const sumBox = $("#mus-img-summary-box");
    if (sumBox) { sumBox.innerHTML = ""; sumBox.classList.add("hidden"); }
    renderImg2SongThumbs();
    syncAutoMtvUI();
  }

  function renderImg2SongThumbs() {
    const cntEl = $("#mus-img-count");
    if (cntEl) cntEl.textContent = `${img2SongItems.length} / 4`;
    $("#mus-img-clear-btn")?.classList.toggle("hidden", img2SongItems.length === 0);
    const wrap = $("#mus-img-thumbs");
    if (!wrap) return;
    wrap.innerHTML = "";
    img2SongItems.forEach((item, i) => {
      const chip = document.createElement("div");
      chip.className = "thumb-chip";
      chip.title = `${item.label}${item.prompt ? " · " + item.prompt : ""}`;
      const img = document.createElement("img");
      img.className = "is-previewable";
      img.alt = item.label;
      img.src = item.preview;
      img.addEventListener("click", () => {
        openLightbox(`<img src="${esc(item.preview)}" alt="${esc(item.label)}" />`, {
          title: item.prompt || item.label,
          filename: item.label,
        });
      });
      const tag = document.createElement("span");
      tag.className = `thumb-src-tag ${item.kind === "gallery" ? "is-gallery" : ""}`;
      tag.textContent = item.kind === "gallery" ? "画廊" : "本地";
      const rm = document.createElement("button");
      rm.type = "button";
      rm.textContent = "×";
      rm.addEventListener("click", e => {
        e.stopPropagation();
        const [removed] = img2SongItems.splice(i, 1);
        if (removed && removed.kind === "file" && removed.preview) URL.revokeObjectURL(removed.preview);
        renderImg2SongThumbs();
        syncAutoMtvUI();
      });
      chip.append(img, tag, rm);
      wrap.appendChild(chip);
    });
  }

  async function composeSongFromImages(andSubmit) {
    if (!img2SongItems.length) {
      toast("请先上传本地图片或从作品画廊选择至少 1 张图片", "err");
      return;
    }
    const composeBtn = $("#mus-img-compose-btn");
    const oneshotBtn = $("#mus-img-oneshot-btn");
    const origComposeTxt = composeBtn.textContent;
    composeBtn.disabled = true;
    oneshotBtn.disabled = true;
    if (andSubmit) oneshotBtn.textContent = "Qwen3.8 赏图谱曲中…";
    else composeBtn.textContent = "Qwen3.8 赏图谱曲中…";

    let ok = false;
    try {
      const fd = new FormData();
      for (const it of img2SongItems) {
        if (it.kind === "gallery") fd.append("image_gallery", it.filename);
        else if (it.file) fd.append("images", it.file, it.file.name);
      }
      fd.append("hint", ($("#mus-img-hint")?.value || "").trim());
      fd.append("target", "both");
      fd.append("lang", $("#mus-img-lang")?.value || "zh");
      fd.append("vocal_pref", $("#mus-img-vocal")?.value || "auto");

      const resp = await apiFetch("/api/music/compose-from-image", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);

      aiDraftBackup = { style: $("#mus-style").value.trim(), lyrics: $("#mus-lyrics").value.trim() };
      $("#mus-ai-undo-btn").classList.remove("hidden");
      if (data.style) $("#mus-style").value = data.style;
      if (data.lyrics) $("#mus-lyrics").value = data.lyrics;
      img2SongSceneSummary = String(data.scene_summary || "").trim();
      img2SongTitle = String(data.title || "").trim();

      const sumBox = $("#mus-img-summary-box");
      if (sumBox && (img2SongSceneSummary || img2SongTitle)) {
        sumBox.innerHTML = `
          <div class="music-img-summary-head">
            <span>🎨 AI 画面意境解读</span>
            ${img2SongTitle ? `<span class="task-meta-chip">推荐歌名 <strong>《${esc(img2SongTitle)}》</strong></span>` : ""}
          </div>
          ${img2SongSceneSummary ? `<div>${esc(img2SongSceneSummary)}</div>` : ""}`;
        sumBox.classList.remove("hidden");
      }
      const sec = ((Number(data.elapsed_ms) || 0) / 1000).toFixed(1);
      toast(andSubmit ? `已完成赏图谱曲 (${sec}s)，正在提交生成歌曲…` : `Qwen3.8 已根据画面生成风格与歌词 (${sec}s)，可微调后创作`, "ok");
      ok = true;
    } catch (err) {
      toast("图生歌曲构思失败：" + err.message, "err");
    } finally {
      composeBtn.disabled = false;
      oneshotBtn.disabled = false;
      composeBtn.textContent = origComposeTxt;
      syncAutoMtvUI();
    }
    if (ok && andSubmit) {
      await submitMusicTask(false);
    }
  }

  async function handlePlanAbc() {
    const style = $("#mus-style").value.trim();
    const lyrics = $("#mus-lyrics").value.trim();
    if (!style) { toast("请先填写风格提示词", "err"); $("#mus-style").focus(); return; }
    if (!lyrics) { toast("请先填写分段歌词", "err"); $("#mus-lyrics").focus(); return; }
    const cotVal = $("#mus-cot").value === "melody" ? "melody" : "full";
    const adv = collectAdvancedParams();
    const payload = { style, lyrics, cot: cotVal };
    if (adv.seed !== undefined) payload.seed = adv.seed;
    if (adv.cfg_scale !== undefined) payload.cfg_scale = adv.cfg_scale;
    if (adv.temperature !== undefined) payload.temperature = adv.temperature;
    if (adv.top_p !== undefined) payload.top_p = adv.top_p;

    const btn = $("#mus-plan-btn");
    btn.disabled = true;
    btn.textContent = "乐谱规划中…";
    try {
      const resp = await apiFetch("/api/music/plan", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(payload),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      const abc = String(data.abc || "").trim();
      $("#mus-abc").value = abc;
      $("#mus-use-abc").checked = Boolean(abc);
      const ms = Number(data.elapsed_ms) || 0;
      $("#mus-abc-status").textContent = abc
        ? `已完成 ABC 乐谱规划（模式：${data.cot || cotVal}${ms > 0 ? ` · 耗时 ${(ms / 1000).toFixed(1)}s` : ""}），可直接编辑后点击「按当前乐谱渲染成品」。`
        : "模型返回了空乐谱，请微调风格提示词或歌词后重试。";
      toast(abc ? "ABC 乐谱生成完成，可直接编辑并渲染" : "返回乐谱为空", abc ? "ok" : "err");
    } catch (err) {
      toast("生成 ABC 乐谱失败：" + err.message, "err");
    } finally {
      btn.disabled = false;
      btn.textContent = "✨ 先生成 ABC 乐谱";
    }
  }

  async function handleTranscribe() {
    if (!refAudioFile) { toast("请先上传参考音频文件", "err"); return; }
    const btn = $("#mus-transcribe-btn");
    btn.disabled = true;
    btn.textContent = "SheetSage2 转谱识别中…";
    try {
      const fd = new FormData();
      fd.append("audio", refAudioFile, refAudioFile.name);
      const resp = await apiFetch("/api/music/transcribe", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      const abc = String(data.abc || "").trim();
      const chips = [];
      if (data.tempo) chips.push(`<span class="task-meta-chip">曲速 <strong>${esc(data.tempo)} BPM</strong></span>`);
      if (data.key) chips.push(`<span class="task-meta-chip">调性 <strong>${esc(data.key)}</strong></span>`);
      if (data.duration_s) chips.push(`<span class="task-meta-chip">时长 <strong>${esc(formatAudioSec(data.duration_s))}</strong></span>`);
      if (data.elapsed_ms) chips.push(`<span class="task-meta-chip">转谱耗时 <strong>${(Number(data.elapsed_ms) / 1000).toFixed(1)}s</strong></span>`);
      const infoBox = $("#mus-transcribe-info");
      infoBox.innerHTML = chips.join("") || `<span class="task-meta-chip">SheetSage2 转谱完成</span>`;
      infoBox.classList.remove("hidden");

      if (abc) {
        $("#mus-abc").value = abc;
        $("#mus-use-abc").checked = true;
        $("#mus-abc-status").textContent = `已从参考音频「${refAudioFile.name}」提取 ABC 乐谱，请修改风格提示词与歌词后点击「按当前乐谱渲染成品」即可生成翻唱！`;
        toast("SheetSage2 转谱完成，ABC 乐谱已自动回填", "ok");
      } else {
        toast("转谱完成，但未提取到有效乐谱", "err");
      }
    } catch (err) {
      toast("音频转谱失败：" + err.message, "err");
    } finally {
      btn.disabled = false;
      btn.textContent = "🎼 SheetSage2 智能转谱";
    }
  }

  async function submitMusicTask(forceUseAbc) {
    const style = $("#mus-style").value.trim();
    const lyrics = $("#mus-lyrics").value.trim();
    const abc = $("#mus-abc").value.trim();
    const useAbc = forceUseAbc === true ? true : Boolean($("#mus-use-abc").checked && abc);

    if (!style) { toast("请填写风格提示词", "err"); $("#mus-style").focus(); return; }
    if (!lyrics) { toast("请填写分段歌词", "err"); $("#mus-lyrics").focus(); return; }
    if (forceUseAbc === true && !abc) {
      toast("当前 ABC 乐谱为空，请先点击「先生成 ABC 乐谱」或通过 SheetSage2 转谱", "err");
      focusWorkflow("abc");
      return;
    }

    const fmt = $("#mus-format").value || "flac";
    const voiceSel = resolveMusicVoiceSelection();
    if (!voiceSel.ok) return;

    const autoMtvOn = (activeWorkflow === "create" || activeWorkflow === "img2song") && Boolean($("#mus-auto-mtv")?.checked);
    const payload = {
      style,
      lyrics,
      cot: $("#mus-cot").value || "full",
      format: fmt,
      output_format: fmt,
      ...collectAdvancedParams(),
    };
    if (useAbc && abc) payload.abc = abc;
    if (activeWorkflow === "img2song") {
      payload.source_mode = "img2song";
      if (img2SongSceneSummary) payload.scene_summary = img2SongSceneSummary;
    }
    const mtvLocalFiles = [];
    if (autoMtvOn) {
      payload.auto_mtv = true;
      payload.mtv_video_mode = $("#mus-auto-mtv-mode")?.value || "t2va";
      payload.mtv_aspect_ratio = $("#mus-auto-mtv-ratio")?.value || "16:9";
      payload.mtv_transition = $("#mus-auto-mtv-trans")?.value || "crossfade";
      payload.mtv_subtitle_style = $("#mus-auto-mtv-substyle")?.value || "classic";
      payload.mtv_burn_lyrics = Boolean($("#mus-auto-mtv-burn-lyrics")?.checked);
      payload.mtv_cover_full_song = Boolean($("#mus-auto-mtv-cover-full")?.checked);
      payload.mtv_anti_liquify = Boolean($("#mus-auto-mtv-anti-liq")?.checked);
      payload.mtv_lip_sync = Boolean($("#mus-auto-mtv-lip-sync")?.checked);
      payload.mtv_clip_duration = 15;
      payload.mtv_auto_keyframes = true;
      if (activeWorkflow === "img2song" && img2SongItems.length > 0) {
        const refSlice = img2SongItems.slice(0, 2);
        const galRefs = refSlice.filter(it => it.kind === "gallery").map(it => it.filename);
        if (galRefs.length) payload.mtv_ref_gallery = galRefs;
        for (const it of refSlice) {
          if (it.kind === "file" && it.file) mtvLocalFiles.push(it.file);
        }
      }
    }
    if (voiceSel.mode === "library") {
      payload.voice_id = voiceSel.voiceId;
      payload.voice_name = voiceSel.voiceName;
      payload.voice_auto_pitch = voiceSel.autoPitch;
    } else if (voiceSel.mode === "upload") {
      payload.voice_name = voiceSel.voiceName;
      payload.save_voice = voiceSel.saveVoice;
      payload.voice_auto_pitch = voiceSel.autoPitch;
    }

    const submitBtn = $("#mus-submit-btn");
    const renderAbcBtn = $("#mus-render-abc-btn");
    submitBtn.disabled = true;
    renderAbcBtn.disabled = true;
    try {
      let resp;
      if (voiceSel.mode === "upload" || mtvLocalFiles.length > 0) {
        const fd = new FormData();
        fd.append("payload", JSON.stringify(payload));
        if (voiceSel.mode === "upload") fd.append("voice_audio", voiceSel.voiceFile, voiceSel.voiceFile.name);
        for (const mf of mtvLocalFiles) fd.append("mtv_refs", mf, mf.name);
        resp = await apiFetch("/api/music/tasks", { method: "POST", body: fd });
      } else {
        resp = await apiFetch("/api/music/tasks", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(payload),
        });
      }
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(autoMtvOn ? `音乐任务已入队 (${data.id || "ok"})，完成后将自动生成 MV` : `音乐任务已入队 (${data.id || "ok"})`, "ok");
      if (voiceSel.mode === "upload" && voiceSel.saveVoice) setTimeout(() => loadVoices(), 1500);
      await loadTasks();
      ensurePolling();
    } catch (err) {
      toast("提交音乐任务失败：" + err.message, "err");
    } finally {
      submitBtn.disabled = false;
      renderAbcBtn.disabled = false;
      syncAutoMtvUI();
    }
  }

  function syncMtvModeUI() {
    const mode = $("#mus-mtv-mode")?.value || "t2va";
    const isImgMode = mode !== "t2va";
    $("#mus-mtv-ref-wrap")?.classList.toggle("hidden", !isImgMode);
    $("#mus-mtv-turbo-wrap")?.classList.toggle("hidden", !isImgMode);
    if (mode === "fl2va") $("#mus-mtv-turbo").value = "fl2v_4step";
    else if (mode === "ref2va") $("#mus-mtv-turbo").value = "ref2v_8step";
    else $("#mus-mtv-turbo").value = "none";
  }

  function onSelectMtvRefs() {
    const picked = Array.from($("#mus-mtv-refs")?.files || []);
    if (mtvRefItems.length + picked.length > 2) {
      toast("MTV 参考图最多支持 2 张（本地上传与画廊选择合计）", "err");
      $("#mus-mtv-refs").value = "";
      return;
    }
    for (const file of picked) {
      mtvRefItems.push({ kind: "file", file, preview: URL.createObjectURL(file), label: file.name });
    }
    $("#mus-mtv-refs").value = "";
    renderMtvRefThumbs();
  }

  function openMtvGalleryPicker() {
    const localItems = mtvRefItems.filter(it => it.kind === "file");
    const galNames = mtvRefItems.filter(it => it.kind === "gallery").map(it => it.filename);
    openGalleryImagePicker({
      maxSelect: 2,
      existingFilenames: galNames,
      externalCount: localItems.length,
      title: "为 MTV 选择作品画廊参考图（最多 2 张）",
      onConfirm: picked => {
        const mapped = (picked || []).map(it => ({
          kind: "gallery",
          filename: it.filename,
          url: it.url,
          preview: it.url,
          label: it.filename,
          prompt: it.prompt || "",
        }));
        mtvRefItems = [...localItems, ...mapped].slice(0, 2);
        renderMtvRefThumbs();
        if (mapped.length) toast(`已从作品画廊选择 ${mapped.length} 张参考图`, "ok");
      },
    });
  }

  function renderMtvRefThumbs() {
    const cntEl = $("#mus-mtv-ref-count");
    if (cntEl) cntEl.textContent = `${mtvRefItems.length} / 2`;
    const wrap = $("#mus-mtv-ref-thumbs");
    if (!wrap) return;
    wrap.innerHTML = "";
    mtvRefItems.forEach((item, i) => {
      const chip = document.createElement("div");
      chip.className = "thumb-chip";
      chip.title = `${item.label}${item.prompt ? " · " + item.prompt : ""}`;
      const img = document.createElement("img");
      img.className = "is-previewable";
      img.alt = item.label;
      img.src = item.preview;
      img.addEventListener("click", () => {
        openLightbox(`<img src="${esc(item.preview)}" alt="${esc(item.label)}" />`, {
          title: item.prompt || item.label,
          filename: item.label,
        });
      });
      const tag = document.createElement("span");
      tag.className = `thumb-src-tag ${item.kind === "gallery" ? "is-gallery" : ""}`;
      tag.textContent = item.kind === "gallery" ? "画廊" : "本地";
      const rm = document.createElement("button");
      rm.type = "button";
      rm.textContent = "×";
      rm.addEventListener("click", e => {
        e.stopPropagation();
        const [removed] = mtvRefItems.splice(i, 1);
        if (removed && removed.kind === "file" && removed.preview) {
          URL.revokeObjectURL(removed.preview);
        }
        renderMtvRefThumbs();
      });
      chip.append(img, tag, rm);
      wrap.appendChild(chip);
    });
  }

  async function loadMtvSongs(preferredFilename) {
    const sel = $("#mus-mtv-song");
    if (!sel) return;
    const prev = preferredFilename || sel.value;
    try {
      const resp = await apiFetch("/api/gallery?type=music&limit=50");
      if (!resp.ok) return;
      const data = await resp.json();
      const items = (data.items || []).filter(it => it.media_type === "music");
      mtvSongsCache = items;
      if (!items.length) {
        sel.innerHTML = `<option value="">暂无已保存歌曲（可先创作歌曲或直接上传本地音频）</option>`;
        syncSelectedMtvSongToUI();
        return;
      }
      sel.innerHTML = items.map(it => {
        const dur = it.duration_s ? ` (${formatAudioSec(it.duration_s)})` : "";
        const style = String(it.style || it.prompt || "").slice(0, 34);
        return `<option value="${esc(it.filename)}">${esc(it.filename)}${esc(dur)}${style ? " · " + esc(style) : ""}</option>`;
      }).join("");
      if (prev && items.some(it => it.filename === prev)) sel.value = prev;
      syncSelectedMtvSongToUI();
      if ($("#mus-mtv-auto-lyrics")?.checked && mtvSegments.length === 0 && !$("#mus-mtv-audio-file")?.files?.[0]) {
        autoCompleteMtvFromAudio();
      }
    } catch (_) {}
  }

  function syncMtvPlayButtonUI() {
    const btn = $("#mus-mtv-song-play-btn");
    const aud = $("#mus-mtv-song-audio");
    if (!btn || !aud) return;
    const playing = Boolean(!aud.paused && !aud.ended && aud.getAttribute("src"));
    btn.textContent = playing ? "⏸ 暂停试听" : "▶ 试听播放";
    btn.classList.toggle("btn-primary", playing);
  }

  function syncMtvSongPreviewSource(localAudio, found) {
    const btn = $("#mus-mtv-song-play-btn");
    const aud = $("#mus-mtv-song-audio");
    if (!btn || !aud) return;

    let nextKey = "";
    if (localAudio) {
      nextKey = `file:${localAudio.name}:${localAudio.size}:${localAudio.lastModified}`;
    } else if (found && found.url) {
      nextKey = `gallery:${found.filename}`;
    }

    if (!nextKey) {
      try { aud.pause(); } catch (_) {}
      aud.removeAttribute("src");
      aud.load();
      if (mtvLocalAudioPreviewUrl) {
        URL.revokeObjectURL(mtvLocalAudioPreviewUrl);
        mtvLocalAudioPreviewUrl = "";
      }
      mtvPreviewKey = "";
      btn.classList.add("hidden");
      aud.classList.add("hidden");
      syncMtvPlayButtonUI();
      return;
    }

    if (nextKey !== mtvPreviewKey) {
      try { aud.pause(); } catch (_) {}
      if (mtvLocalAudioPreviewUrl) {
        URL.revokeObjectURL(mtvLocalAudioPreviewUrl);
        mtvLocalAudioPreviewUrl = "";
      }
      if (localAudio) {
        mtvLocalAudioPreviewUrl = URL.createObjectURL(localAudio);
        aud.src = mtvLocalAudioPreviewUrl;
      } else {
        aud.src = found.url;
      }
      mtvPreviewKey = nextKey;
    }

    btn.classList.remove("hidden");
    btn.title = localAudio
      ? `优先试听本地上传音频：${localAudio.name}`
      : `试听选中歌曲：${found?.filename || ""}`;
    syncMtvPlayButtonUI();
  }

  function toggleMtvSongPreview() {
    const aud = $("#mus-mtv-song-audio");
    if (!aud || !aud.getAttribute("src")) {
      toast("请先选择一首歌曲或上传本地音频", "err");
      return;
    }
    aud.classList.remove("hidden");
    if (aud.paused || aud.ended) {
      aud.play().catch(err => toast("音频播放失败：" + err.message, "err"));
    } else {
      aud.pause();
    }
  }

  function syncSelectedMtvSongToUI() {
    const localAudio = $("#mus-mtv-audio-file")?.files?.[0] || null;
    const fname = $("#mus-mtv-song")?.value || "";
    const found = mtvSongsCache.find(it => it.filename === fname);
    syncMtvSongPreviewSource(localAudio, found);
    const metaBadge = $("#mus-mtv-song-meta");
    if (localAudio) {
      if (metaBadge) {
        const durTxt = mtvLocalDurationS > 0 ? formatAudioSec(mtvLocalDurationS) : "待识别时长";
        metaBadge.classList.remove("hidden");
        metaBadge.innerHTML = `<span>本地音频：<strong>${esc(localAudio.name)}</strong> · ${esc(durTxt)}</span><span>${$("#mus-mtv-lyrics")?.value.trim() ? "已有歌词" : "可自动识别歌词"}</span>`;
      }
      return;
    }
    if (!found) {
      if (metaBadge) metaBadge.classList.add("hidden");
      return;
    }
    if (found.lyrics && $("#mus-mtv-lyrics")) $("#mus-mtv-lyrics").value = found.lyrics;
    if (metaBadge) {
      metaBadge.classList.remove("hidden");
      const durTxt = found.duration_s ? formatAudioSec(found.duration_s) : "未知时长";
      const lyrTxt = found.lyrics ? `已加载歌词（${found.lyrics.split(/\n+/).length} 行）` : "暂无歌词（支持 Whisper 自动提取）";
      metaBadge.innerHTML = `<span>歌曲时长：<strong>${esc(durTxt)}</strong></span><span>${esc(lyrTxt)}</span>`;
    }
    updateMtvSegSummary();
  }

  function onSelectMtvSong(triggerAuto) {
    mtvLocalDurationS = 0;
    syncSelectedMtvSongToUI();
    if (triggerAuto && $("#mus-mtv-auto-lyrics")?.checked) {
      autoCompleteMtvFromAudio();
    }
  }

  function probeLocalAudioDuration(file) {
    return new Promise(resolve => {
      if (!file) { resolve(0); return; }
      const url = URL.createObjectURL(file);
      const audio = new Audio();
      const done = dur => { URL.revokeObjectURL(url); resolve(Number.isFinite(dur) && dur > 0 ? dur : 0); };
      audio.addEventListener("loadedmetadata", () => done(audio.duration), { once: true });
      audio.addEventListener("error", () => done(0), { once: true });
      audio.src = url;
    });
  }

  async function onSelectMtvLocalAudio() {
    const file = $("#mus-mtv-audio-file")?.files?.[0] || null;
    if (!file) { mtvLocalDurationS = 0; syncSelectedMtvSongToUI(); return; }
    mtvLocalDurationS = await probeLocalAudioDuration(file);
    syncSelectedMtvSongToUI();
    if ($("#mus-mtv-auto-lyrics")?.checked) {
      await extractMtvLyricsFromAudio(false, true);
    }
  }

  function getSelectedMtvSongMeta() {
    const fname = $("#mus-mtv-song")?.value || "";
    const found = mtvSongsCache.find(it => it.filename === fname);
    const localAudio = $("#mus-mtv-audio-file")?.files?.[0] || null;
    const lyricsBoxVal = $("#mus-mtv-lyrics")?.value.trim() || "";
    const dur = localAudio ? mtvLocalDurationS : (found?.duration_s || 0);
    return {
      musicFilename: fname,
      style: found?.style || $("#mus-style")?.value.trim() || "",
      lyrics: lyricsBoxVal || found?.lyrics || $("#mus-lyrics")?.value.trim() || "",
      theme: $("#mus-ai-theme")?.value.trim() || "",
      durationS: dur,
    };
  }

  function updateMtvSegSummary() {
    const sumEl = $("#mus-mtv-seg-summary");
    const emptyEl = $("#mus-mtv-seg-empty");
    if (!sumEl || !emptyEl) return;
    if (!mtvSegments.length) {
      sumEl.classList.add("hidden");
      emptyEl.classList.remove("hidden");
      return;
    }
    emptyEl.classList.add("hidden");
    sumEl.classList.remove("hidden");
    const totalRaw = mtvSegments.reduce((acc, s) => acc + Math.max(4, Math.min(15, Number(s.duration) || 10)), 0);
    const transMode = $("#mus-mtv-trans")?.value || "crossfade";
    const overlap = transMode === "crossfade" && mtvSegments.length > 1 ? (mtvSegments.length - 1) * 0.5 : 0;
    const totalVid = Math.max(0, totalRaw - overlap);
    const meta = getSelectedMtvSongMeta();
    const songDur = meta.durationS || 0;
    const covTxt = songDur > 0
      ? (totalVid + 0.5 >= songDur ? "✅ 已覆盖全曲（不重复播放）" : `⚡ 覆盖 ${Math.round((totalVid / songDur) * 100)}%（建议再补少量镜头或开启全覆盖）`)
      : `有效成片时长 ${totalVid.toFixed(0)}s`;
    sumEl.innerHTML = `<span>AI 规划 <strong>${mtvSegments.length}</strong> 个场景 · 成片约 <strong>${totalVid.toFixed(0)}s</strong>${songDur > 0 ? ` / 歌曲 <strong>${formatAudioSec(songDur)}</strong>` : ""}</span><span>${esc(covTxt)}</span>`;
  }

  function renderMtvSegments() {
    const list = $("#mus-mtv-seg-list");
    if (!list) return;
    list.innerHTML = "";
    mtvSegments.forEach((seg, idx) => {
      const card = document.createElement("div");
      card.className = "music-mtv-seg-card";
      card.innerHTML = `
        <div class="music-mtv-seg-head">
          <span class="badge badge-queued">第 ${idx + 1} 镜</span>
          <input type="text" class="mus-seg-sec" value="${esc(seg.section || `[scene ${idx + 1}]`)}" placeholder="段落标记如 [verse]" />
          <label style="display:inline-flex;align-items:center;gap:4px;font-size:11.5px;margin:0">
            时长(秒) <input type="number" class="music-mtv-seg-dur mus-seg-dur" min="4" max="15" step="1" value="${esc(Math.max(4, Math.min(15, Math.round(Number(seg.duration) || 15))))}" />
          </label>
          <button type="button" class="btn btn-danger btn-sm mus-seg-del">删除</button>
        </div>
        ${seg.lyric_excerpt ? `<div class="music-mtv-lyric-box">🎵 ${esc(seg.lyric_excerpt)}</div>` : ""}
        <textarea class="music-mtv-seg-prompt mus-seg-prompt" rows="2" placeholder="MiniMax-H3 英文视频镜头描述...">${esc(seg.prompt || "")}</textarea>
      `;
      card.querySelector(".mus-seg-sec").addEventListener("input", e => { seg.section = e.target.value; });
      card.querySelector(".mus-seg-dur").addEventListener("input", e => {
        const v = Number.parseFloat(e.target.value);
        seg.duration = Number.isFinite(v) ? Math.max(4, Math.min(15, v)) : 15;
        updateMtvSegSummary();
      });
      card.querySelector(".mus-seg-prompt").addEventListener("input", e => { seg.prompt = e.target.value; });
      card.querySelector(".mus-seg-del").addEventListener("click", () => {
        mtvSegments.splice(idx, 1);
        renderMtvSegments();
      });
      list.appendChild(card);
    });
    updateMtvSegSummary();
  }

  async function extractMtvLyricsFromAudio(forceASR, autoPlan) {
    const localAudio = $("#mus-mtv-audio-file")?.files?.[0] || null;
    const songFilename = $("#mus-mtv-song")?.value || "";
    if (!localAudio && !songFilename) {
      toast("请先选择一首已创作歌曲，或上传本地音频文件", "err");
      return;
    }
    const asrBtn = $("#mus-mtv-asr-btn");
    const sbBtn = $("#mus-mtv-sb-btn");
    const origAsr = asrBtn?.textContent || "";
    if (asrBtn) { asrBtn.disabled = true; asrBtn.textContent = "音频识别分段中…"; }
    if (sbBtn && autoPlan) { sbBtn.disabled = true; sbBtn.textContent = "自动读取歌词并分段策划中…"; }

    try {
      const meta = getSelectedMtvSongMeta();
      const fd = new FormData();
      if (localAudio) fd.append("audio", localAudio, localAudio.name);
      else fd.append("music_filename", songFilename);
      fd.append("force_asr", forceASR ? "true" : "false");
      fd.append("auto_storyboard", autoPlan ? "true" : "false");
      fd.append("cover_full_song", $("#mus-mtv-cover-full")?.checked ? "true" : "false");
      fd.append("clip_count", $("#mus-mtv-clips")?.value || "0");
      fd.append("clip_duration", $("#mus-mtv-clip-dur")?.value || "15");
      fd.append("video_mode", $("#mus-mtv-mode")?.value || "t2va");
      fd.append("lip_sync", $("#mus-mtv-lip-sync")?.checked ? "true" : "false");
      fd.append("style", meta.style);
      fd.append("theme", meta.theme);

      const resp = await apiFetch("/api/music/mtv/extract-lyrics", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      if (data.lyrics && $("#mus-mtv-lyrics")) $("#mus-mtv-lyrics").value = data.lyrics;
      if (Number(data.song_duration_s) > 0 && localAudio) mtvLocalDurationS = Number(data.song_duration_s);
      syncSelectedMtvSongToUI();
      if (Array.isArray(data.segments) && data.segments.length) {
        mtvSegments = data.segments;
        renderMtvSegments();
        toast(`已完成音频${data.source === "whisper" ? " Whisper 识别" : "读取"}与 ${mtvSegments.length} 段全曲分镜生成 (${((data.elapsed_ms || 0) / 1000).toFixed(1)}s)`, "ok");
      } else {
        toast(`已提取音频歌词（识别 ${data.cue_count || 0} 句），可直接点击生成分段提示词`, "ok");
      }
    } catch (err) {
      toast("音频歌词识别与分段失败：" + err.message, "err");
    } finally {
      if (asrBtn) { asrBtn.disabled = false; asrBtn.textContent = origAsr; }
      if (sbBtn && autoPlan) { sbBtn.disabled = false; sbBtn.textContent = "🎼 根据所选歌曲歌词生成分段提示词"; }
    }
  }

  async function autoCompleteMtvFromAudio() {
    const localAudio = $("#mus-mtv-audio-file")?.files?.[0] || null;
    const meta = getSelectedMtvSongMeta();
    if (localAudio || (meta.musicFilename && (!meta.lyrics || !meta.durationS))) {
      await extractMtvLyricsFromAudio(false, true);
      return;
    }
    if (meta.style || meta.lyrics || meta.theme) {
      await handleMtvStoryboard(true);
    }
  }

  async function handleMtvStoryboard(isAuto) {
    const meta = getSelectedMtvSongMeta();
    if (!meta.style && !meta.lyrics && !meta.theme && !meta.musicFilename) {
      if (!isAuto) toast("请先选择歌曲或填写风格/歌词再生成分镜", "err");
      return;
    }
    const btn = $("#mus-mtv-sb-btn");
    const origTxt = btn.textContent;
    btn.disabled = true;
    btn.textContent = "Qwen3.8 分段策划中…";
    try {
      const resp = await apiFetch("/api/music/mtv/storyboard", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          music_filename: meta.musicFilename,
          style: meta.style,
          lyrics: meta.lyrics,
          theme: meta.theme,
          clip_count: Number.parseInt($("#mus-mtv-clips").value, 10) || 0,
          clip_duration: Number.parseFloat($("#mus-mtv-clip-dur").value) || 15,
          song_duration_s: meta.durationS || 0,
          cover_full_song: Boolean($("#mus-mtv-cover-full")?.checked),
          video_mode: $("#mus-mtv-mode").value || "t2va",
          lip_sync: Boolean($("#mus-mtv-lip-sync")?.checked),
        }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      if (Array.isArray(data.segments) && data.segments.length) {
        mtvSegments = data.segments;
      } else {
        const scenes = Array.isArray(data.scenes) ? data.scenes : [];
        const d = Number.parseFloat($("#mus-mtv-clip-dur").value) || 15;
        mtvSegments = scenes.map((p, i) => ({ section: `[scene ${i + 1}]`, lyric_excerpt: "", duration: d, prompt: p }));
      }
      renderMtvSegments();
      const totalVid = Number(data.total_video_duration_s) || mtvSegments.reduce((a, s) => a + (Number(s.duration) || 15), 0);
      toast(`已生成 ${mtvSegments.length} 段歌词对应分镜（视频总长 ${Math.round(totalVid)}s，${((data.elapsed_ms || 0) / 1000).toFixed(1)}s）`, "ok");
    } catch (err) {
      toast("生成 MTV 分镜失败：" + err.message, "err");
    } finally {
      btn.disabled = false;
      btn.textContent = "🎼 根据所选歌曲歌词生成分段提示词";
    }
  }

  async function submitMTVTask() {
    const songFilename = $("#mus-mtv-song")?.value || "";
    const localAudio = $("#mus-mtv-audio-file")?.files?.[0] || null;
    if (!songFilename && !localAudio) {
      toast("请先选择一首已创作歌曲，或上传本地音频文件", "err");
      return;
    }
    const mode = $("#mus-mtv-mode").value || "t2va";
    const autoKf = Boolean($("#mus-mtv-auto-kf")?.checked);
    if (mode !== "t2va" && !mtvRefItems.length && !autoKf) {
      toast("图生视频模式请至少上传或从画廊选择 1 张参考图，或勾选「自动用 Z-Image-Turbo 绘制关键帧」", "err");
      return;
    }

    const meta = getSelectedMtvSongMeta();
    const validSegs = mtvSegments.filter(s => String(s.prompt || "").trim() !== "");
    if (mtvSegments.length > 0 && validSegs.length === 0) {
      toast("当前分段提示词均为空，请填写或重新生成分镜", "err");
      return;
    }

    const voiceSel = resolveMusicVoiceSelection();
    if (!voiceSel.ok) return;

    const fd = new FormData();
    if (localAudio) fd.append("audio", localAudio, localAudio.name);
    else fd.append("music_filename", songFilename);
    if (voiceSel.mode === "library") {
      fd.append("voice_id", voiceSel.voiceId);
      fd.append("voice_name", voiceSel.voiceName);
      fd.append("voice_auto_pitch", voiceSel.autoPitch ? "true" : "false");
    } else if (voiceSel.mode === "upload") {
      fd.append("voice_audio", voiceSel.voiceFile, voiceSel.voiceFile.name);
      fd.append("voice_name", voiceSel.voiceName);
      fd.append("save_voice", voiceSel.saveVoice ? "true" : "false");
      fd.append("voice_auto_pitch", voiceSel.autoPitch ? "true" : "false");
    }
    fd.append("style", meta.style);
    fd.append("lyrics", meta.lyrics);
    fd.append("theme", meta.theme);
    fd.append("video_mode", mode);
    fd.append("clip_count", validSegs.length > 0 ? String(validSegs.length) : ($("#mus-mtv-clips").value || "0"));
    fd.append("clip_duration", $("#mus-mtv-clip-dur").value || "15");
    fd.append("song_duration_s", String(meta.durationS || 0));
    fd.append("cover_full_song", $("#mus-mtv-cover-full")?.checked ? "true" : "false");
    fd.append("aspect_ratio", $("#mus-mtv-ratio").value || "16:9");
    fd.append("duration_mode", $("#mus-mtv-dur-mode").value || "full_song");
    fd.append("transition", $("#mus-mtv-trans").value || "fade_black");
    fd.append("burn_lyrics", $("#mus-mtv-burn-lyrics").checked ? "true" : "false");
    fd.append("subtitle_style", mtvSubtitleStyle || "classic");
    fd.append("anti_liquify", $("#mus-mtv-anti-liq").checked ? "true" : "false");
    fd.append("lip_sync", $("#mus-mtv-lip-sync")?.checked ? "true" : "false");
    fd.append("auto_keyframes", autoKf ? "true" : "false");
    fd.append("turbo", $("#mus-mtv-turbo").value || "none");
    if (validSegs.length > 0) {
      fd.append("segments", JSON.stringify(validSegs));
    }
    for (const item of mtvRefItems) {
      if (item.kind === "gallery") fd.append("ref_gallery", item.filename);
      else if (item.file) fd.append("refs", item.file, item.file.name);
    }

    const btn = $("#mus-mtv-submit-btn");
    btn.disabled = true;
    try {
      const resp = await apiFetch("/api/music/mtv/tasks", { method: "POST", body: fd });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(`MTV 生成任务已入队 (${data.id || "ok"})`, "ok");
      await loadTasks();
      ensurePolling();
    } catch (err) {
      toast("提交 MTV 任务失败：" + err.message, "err");
    } finally {
      btn.disabled = false;
    }
  }

  async function loadTasks() {
    try {
      const [rMus, rMtv] = await Promise.all([apiFetch("/api/tasks?kind=music"), apiFetch("/api/tasks?kind=mtv")]);
      if (!rMus.ok && !rMtv.ok) return;
      const dMus = rMus.ok ? await rMus.json().catch(() => ({})) : {};
      const dMtv = rMtv.ok ? await rMtv.json().catch(() => ({})) : {};
      const tasks = [...(dMus.tasks || []), ...(dMtv.tasks || [])].sort((a, b) =>
        String(b.created_at || "").localeCompare(String(a.created_at || ""))
      );
      lastTasks = tasks;
      lastSyncAt = Date.now();
      renderTasks(tasks);
      if (tasks.some(t => t.status === "queued" || t.status === "running")) ensurePolling();
      else stopPolling();
    } catch (_) {}
  }

  function taskSignature(t) {
    return [
      t.status, t.stage, t.stage_label, t.progress, t.step, t.total_steps, t.step_rate, t.eta_seconds,
      t.progress_detail, t.queue_position, t.elapsed_ms, t.error,
      t.params?.cot, t.params?.format, t.params?.seed, t.params?.has_abc,
      t.params?.auto_mtv, t.params?.source_mode, t.result?.auto_mtv_task_id,
      t.result?.item?.url, t.result?.duration_s, t.result?.truncated, (t.result?.abc || "").length,
    ].join("|");
  }

  function formatMusicEtaText(t, deltaSec) {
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
    if (t.kind === "mtv") return buildMTVTaskCardHTML(t);
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "创作中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 30)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 18) : pct);
    const stageLabel = t.stage_label || (t.status === "running" ? "YuE2-3B NPU 推理与 48kHz 音频解码中…" : stLabel);
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);

    const fmt = String(t.params?.format || t.params?.output_format || item?.params?.format || "flac").toUpperCase();
    const cot = t.params?.cot || "full";
    const abc = t.result?.abc || item?.params?.abc || t.params?.abc || "";
    const styleText = t.params?.style || item?.params?.style || t.prompt || "";
    const lyricsText = t.params?.lyrics || item?.params?.lyrics || "";
    const durS = t.result?.duration_s ?? item?.params?.duration_s;
    const sampleRate = t.result?.sample_rate ?? item?.params?.sample_rate ?? 48000;
    const truncated = Boolean(t.result?.truncated ?? item?.params?.truncated);
    const usedCustomAbc = Boolean(t.params?.has_abc || t.params?.abc);
    const clonedVoice = t.result?.voice_name || t.params?.voice_name || item?.params?.voice_name || "";
    const sceneSummary = t.params?.scene_summary || item?.params?.scene_summary || "";
    const autoMtvOn = Boolean(t.params?.auto_mtv);
    const autoMtvTaskId = t.result?.auto_mtv_task_id || "";

    const chips = [];
    if (t.status === "queued" && t.queue_position > 0) {
      chips.push(`<span class="task-meta-chip">排队位次 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    }
    if (t.params?.source_mode === "img2song") chips.push(`<span class="task-meta-chip">🖼️ <strong>图生歌曲</strong></span>`);
    if (autoMtvOn && !autoMtvTaskId) chips.push(`<span class="task-meta-chip">🎬 <strong>完成后自动生成 MV</strong></span>`);
    if (autoMtvTaskId) chips.push(`<span class="task-meta-chip">🎬 <strong>已自动触发 MV (${esc(autoMtvTaskId)})</strong></span>`);
    if (t.total_steps > 0 && isActive) {
      chips.push(`<span class="task-meta-chip">词元 <strong>${t.step || 0} / ~${t.total_steps}</strong></span>`);
    }
    if (t.step_rate) chips.push(`<span class="task-meta-chip">速率 <strong>${esc(t.step_rate)}</strong></span>`);
    if (clonedVoice) chips.push(`<span class="task-meta-chip">🎙️ <strong>克隆声纹 · ${esc(clonedVoice)}</strong></span>`);
    if (usedCustomAbc) chips.push(`<span class="task-meta-chip">🎼 <strong>按指定 ABC 渲染</strong></span>`);
    if (durS) chips.push(`<span class="task-meta-chip">成品时长 <strong>${esc(formatAudioSec(durS))}</strong></span>`);
    if (item) chips.push(`<span class="task-meta-chip">规格 <strong>${esc(fmt)} · ${(Number(sampleRate) / 1000).toFixed(0)} kHz</strong></span>`);
    if (truncated) chips.push(`<span class="task-meta-chip">⚠️ <strong>达到 token 上限截断</strong></span>`);

    const seedTag = t.params?.seed !== undefined && t.params?.seed !== "" ? ` · seed ${esc(t.params.seed)}` : "";
    const dlUrl = item ? buildDownloadUrl(item.url) : "";

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>cot=${esc(cot)} · ${esc(fmt)}${seedTag}</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-elapsed-id="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-eta-id="${esc(t.id)}">${formatMusicEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm mus-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
        </div>
      </div>
      <div class="task-progress-box">
        <div class="task-progress-row">
          <div class="task-progress-track"><div class="task-progress-fill is-${esc(t.status)}" style="width:${barW}%"></div></div>
          <span class="task-progress-pct">${t.status === "running" && !t.progress ? "推理中" : `${pct}%`}</span>
        </div>
        <div class="task-progress-meta">
          <span class="task-stage-label"><span class="task-stage-dot is-${esc(t.status)}"></span>${esc(stageLabel)}</span>
          ${chips.join("")}
        </div>
        ${isActive && t.progress_detail ? `<div class="task-progress-detail" style="font-size:11.5px;color:var(--text-muted);margin-top:4px">${esc(t.progress_detail)}</div>` : ""}
      </div>
      ${styleText ? `<div style="font-size:12.5px"><strong>风格：</strong>${esc(styleText)}</div>` : ""}
      ${sceneSummary ? `<details class="task-expanded-box"><summary>🎨 查看 AI 画面意境解读</summary><div class="task-expanded-text" style="white-space:pre-wrap">${esc(sceneSummary)}</div></details>` : ""}
      ${lyricsText ? `<details class="task-expanded-box"><summary>查看提交歌词</summary><div class="task-expanded-text" style="white-space:pre-wrap">${esc(lyricsText)}</div></details>` : ""}
      ${abc ? `<details class="task-expanded-box"><summary>🎼 查看成品 ABC 乐谱</summary>
        <div class="row" style="margin-top:6px;gap:6px">
          <button type="button" class="btn btn-sm mus-copy-abc" data-id="${esc(t.id)}">复制乐谱</button>
          <button type="button" class="btn btn-sm mus-dl-abc" data-id="${esc(t.id)}">下载 .abc</button>
          <button type="button" class="btn btn-sm mus-load-abc" data-id="${esc(t.id)}">回填编辑器再创作</button>
        </div>
        <div class="task-expanded-text" style="white-space:pre-wrap">${esc(abc)}</div>
      </details>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div class="music-audio-box">
          <audio class="music-audio-player mus-task-audio" controls preload="metadata" src="${esc(item.url)}"></audio>
          <div class="row" style="flex-wrap:wrap;gap:6px">
            <a class="btn btn-sm btn-primary" href="${esc(dlUrl)}" download="${esc(item.filename)}">下载 ${esc(fmt)}</a>
            <button type="button" class="btn btn-sm mus-make-mtv" data-file="${esc(item.filename)}">🎬 用此歌曲做 MTV</button>
            <a class="btn btn-sm" href="/gallery?type=music">在作品画廊中查看</a>
            <button type="button" class="btn btn-sm mus-del" data-id="${esc(t.id)}">删除记录</button>
            <button type="button" class="btn btn-danger btn-sm mus-del-file" data-id="${esc(t.id)}">删除含文件</button>
            <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)} · ${formatBytes(item.size_bytes)}</span>
          </div>
        </div>`
      : (!isActive ? `<div class="row" style="margin-top:4px"><button type="button" class="btn btn-sm mus-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  function buildMTVTaskCardHTML(t) {
    const item = t.result?.item;
    const isActive = t.status === "queued" || t.status === "running";
    const stLabel = { queued: "排队中", running: "MTV 制作中", succeeded: "已完成", failed: "失败", canceled: "已取消" }[t.status] || t.status;
    const pct = t.status === "succeeded" ? 100 : (t.status === "queued" ? 0 : Math.max(0, Math.min(100, Number(t.progress) || 10)));
    const barW = t.status === "queued" ? 12 : (t.status === "running" ? Math.max(pct, 10) : pct);
    const stageLabel = t.stage_label || stLabel;
    const elapsedSec = typeof t.elapsed_seconds === "number" ? t.elapsed_seconds : Math.floor((t.elapsed_ms || 0) / 1000);
    const mode = String(t.params?.video_mode || "t2va").toUpperCase();
    const clips = t.params?.clip_count || 2;
    const durS = t.result?.duration_s ?? item?.duration_s;
    const scenes = t.result?.scene_prompts || item?.params?.scene_prompts || [];
    const segs = t.result?.segments || item?.params?.segments || [];
    const storyboardText = Array.isArray(segs) && segs.length
      ? segs.map((s, i) => `第 ${i + 1} 镜 ${s.section || ""} (${Math.round(Number(s.duration) || 10)}s)${s.lyric_excerpt ? ` · 歌词: ${s.lyric_excerpt}` : ""}\n${s.prompt || ""}`).join("\n\n")
      : (Array.isArray(scenes) ? scenes.map((s, i) => `${i + 1}. ${s}`).join("\n\n") : "");
    const segCount = (Array.isArray(segs) && segs.length) || (Array.isArray(scenes) ? scenes.length : 0);

    const chips = [`<span class="task-meta-chip">🎬 <strong>MTV · ${esc(mode)} · ${esc(clips)} 镜</strong></span>`];
    if (t.status === "queued" && t.queue_position > 0) chips.push(`<span class="task-meta-chip">排队位次 <strong>前方第 ${t.queue_position} 位</strong></span>`);
    if (durS) chips.push(`<span class="task-meta-chip">成品时长 <strong>${esc(formatAudioSec(durS))}</strong></span>`);
    if (t.params?.burn_lyrics) chips.push(`<span class="task-meta-chip"><strong>歌词字幕</strong></span>`);
    const lipFrames = Number(t.result?.lipsync_frames || 0);
    if (lipFrames > 0) chips.push(`<span class="task-meta-chip">👄 <strong>已对口型 · ${lipFrames} 帧</strong></span>`);
    else if (t.params?.lip_sync) chips.push(`<span class="task-meta-chip">👄 <strong>AI 对口型</strong></span>`);

    return `<div class="task-head">
        <div class="row"><span class="badge badge-${esc(t.status)}">${stLabel}</span><code>MTV · ${esc(mode)} · ${esc(t.params?.aspect_ratio || "16:9")}</code></div>
        <div class="task-timing">
          ${t.status === "queued" ? `<span>排队等待中</span>` : `<span>已耗时 <strong data-elapsed-id="${esc(t.id)}">${formatSec(elapsedSec)}</strong></span>`}
          ${isActive ? `<span class="task-eta">预计剩余 <span data-eta-id="${esc(t.id)}">${formatMusicEtaText(t, 0)}</span></span>` : ""}
          ${isActive ? `<button type="button" class="btn btn-danger btn-sm mus-cancel" data-id="${esc(t.id)}">取消任务</button>` : ""}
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
        ${isActive && t.progress_detail ? `<div class="task-progress-detail" style="font-size:11.5px;color:var(--text-muted);margin-top:4px">${esc(t.progress_detail)}</div>` : ""}
      </div>
      ${t.prompt ? `<div style="font-size:12.5px"><strong>配乐：</strong>${esc(t.prompt)}</div>` : ""}
      ${storyboardText ? `<details class="task-expanded-box"><summary>🎞️ 查看 MTV 歌词分段提示词（${segCount} 镜）</summary><div class="task-expanded-text" style="white-space:pre-wrap">${esc(storyboardText)}</div></details>` : ""}
      ${t.error ? `<div class="form-error">${esc(t.error)}</div>` : ""}
      ${item ? `<div><video class="mus-task-video" controls playsinline preload="metadata" src="${esc(item.url)}" style="width:100%;max-height:360px;border-radius:8px;background:#000"></video>
        <div class="row" style="margin-top:8px;flex-wrap:wrap;gap:6px">
          <a class="btn btn-sm btn-primary" href="${esc(buildDownloadUrl(item.url))}" download="${esc(item.filename)}">下载 MTV MP4</a>
          <a class="btn btn-sm" href="/gallery?type=videos">在作品画廊中查看</a>
          <button type="button" class="btn btn-sm mus-del" data-id="${esc(t.id)}">删除记录</button>
          <button type="button" class="btn btn-danger btn-sm mus-del-file" data-id="${esc(t.id)}">删除含文件</button>
          <span style="font-size:12px;color:var(--text-muted)">总耗时 ${formatDuration(t.elapsed_ms)} · ${formatBytes(item.size_bytes)}</span>
        </div></div>`
      : (!isActive ? `<div class="row" style="margin-top:4px"><button type="button" class="btn btn-sm mus-del" data-id="${esc(t.id)}">删除记录</button></div>` : "")}`;
  }

  function getTaskAbc(t) {
    return t?.result?.abc || t?.result?.item?.params?.abc || t?.params?.abc || "";
  }

  function renderTasks(tasks) {
    const box = $("#mus-task-list");
    if (!box) return;
    if (!tasks.length) {
      cardSigs.clear();
      etaCeilingByTask.clear();
      etaStatusByTask.clear();
      box.innerHTML = `<div style="color:var(--text-muted)">暂无音乐创作任务。提交后系统将在 NPU 7 串行推理并自动保存 48 kHz 成品至作品画廊。</div>`;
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
        card.querySelectorAll(".mus-cancel").forEach(b => b.addEventListener("click", async () => {
          try {
            await apiFetch(`/api/tasks/${encodeURIComponent(b.dataset.id)}`, { method: "DELETE" });
            toast("已请求取消音乐任务");
            loadTasks();
          } catch (err) { toast("取消失败：" + err.message, "err"); }
        }));
        card.querySelectorAll(".mus-del").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, false)));
        card.querySelectorAll(".mus-del-file").forEach(b => b.addEventListener("click", () => deleteTask(b.dataset.id, true)));
        card.querySelectorAll(".mus-copy-abc").forEach(b => b.addEventListener("click", () => copyText(getTaskAbc(t), "成品 ABC 乐谱")));
        card.querySelectorAll(".mus-dl-abc").forEach(b => b.addEventListener("click", () => downloadTextFile(getTaskAbc(t), `yue2_${t.id}.abc`)));
        card.querySelectorAll(".mus-load-abc").forEach(b => b.addEventListener("click", () => {
          const abc = getTaskAbc(t);
          if (!abc) return;
          $("#mus-abc").value = abc;
          $("#mus-use-abc").checked = true;
          $("#mus-abc-status").textContent = `已从任务 ${t.id} 回填 ABC 乐谱，可编辑后重新渲染。`;
          focusWorkflow("abc");
          toast("已将成品 ABC 乐谱回填至编辑器", "ok");
        }));
        card.querySelectorAll(".mus-task-audio").forEach(aud => aud.addEventListener("play", () => {
          box.querySelectorAll(".mus-task-audio").forEach(o => { if (o !== aud) { try { o.pause(); } catch (_) {} } });
        }));
        card.querySelectorAll(".mus-make-mtv").forEach(b => b.addEventListener("click", async () => {
          const fname = b.dataset.file;
          if (t.params?.style) $("#mus-style").value = t.params.style;
          if (t.params?.lyrics) {
            $("#mus-lyrics").value = t.params.lyrics;
            $("#mus-mtv-lyrics").value = t.params.lyrics;
          }
          mtvSegments = [];
          renderMtvSegments();
          focusWorkflow("mtv");
          await loadMtvSongs(fname);
          toast(`已选中歌曲 ${fname}，正在同步歌词与全曲分段提示词`, "ok");
        }));
        cardSigs.set(t.id, sig);
      }
      if (box.children[idx] !== card) box.insertBefore(card, box.children[idx] || null);
    });
  }

  async function deleteTask(id, deleteFile) {
    if (deleteFile && !confirm("确认同时删除该任务记录以及磁盘音频文件和画廊条目？此操作不可撤销。")) return;
    try {
      const resp = await apiFetch(`/api/tasks/${encodeURIComponent(id)}${deleteFile ? "?delete_file=1" : ""}`, { method: "DELETE" });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      toast(deleteFile ? "已删除任务记录及音频文件" : "已删除任务记录", "ok");
      loadTasks();
    } catch (err) { toast("删除失败：" + err.message, "err"); }
  }

  async function clearFinishedTasks() {
    try {
      const [r1, r2] = await Promise.all([
        apiFetch("/api/tasks?kind=music", { method: "DELETE" }),
        apiFetch("/api/tasks?kind=mtv", { method: "DELETE" }),
      ]);
      const d1 = r1.ok ? await r1.json().catch(() => ({})) : {};
      const d2 = r2.ok ? await r2.json().catch(() => ({})) : {};
      const total = (d1.deleted || 0) + (d2.deleted || 0);
      toast(total > 0 ? `已清空 ${total} 条已结束音乐/MTV 任务记录` : "暂无可清空的已结束任务", "ok");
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
      if (etaEl) etaEl.textContent = formatMusicEtaText(t, deltaSec);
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
  document.addEventListener("srvor:ready", () => { loadTasks(); loadVoices(); });
  document.addEventListener("srvor:tab", e => { if (e.detail === "music") { loadTasks(); loadVoices(); } });
})();
