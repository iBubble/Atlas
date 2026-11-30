/**
 * Step 4 专业离线视频剪辑与字幕编辑工作台
 * 暴露 window.STUDIO.editorView = { render(project), onEnter(project), onLeave() }
 */
(function () {
  'use strict';

  const S = () => window.STUDIO || {};

  // 预设字幕与标题样式模板
  const SUB_PRESETS = {
    gold_title: {
      label: '电影金主标题',
      kind: 'title',
      font_family: 'Noto Serif CJK SC',
      font_size: 54,
      bold: true,
      italic: false,
      color: '#F6D365',
      opacity: 1,
      outline_color: '#1A1200',
      outline_width: 3,
      shadow: 2,
      bg_enabled: false,
      bg_color: '#000000',
      bg_opacity: 0.5,
      align: 'center',
      pos_x: 50,
      pos_y: 46,
    },
    teal_badge: {
      label: '青绿角标',
      kind: 'badge',
      font_family: 'Noto Sans CJK SC',
      font_size: 26,
      bold: true,
      italic: false,
      color: '#ECFEFF',
      opacity: 1,
      outline_color: '#042F2E',
      outline_width: 0,
      shadow: 0,
      bg_enabled: true,
      bg_color: '#0F766E',
      bg_opacity: 0.85,
      align: 'left',
      pos_x: 8,
      pos_y: 12,
    },
    dark_caption: {
      label: '黑底白字解说',
      kind: 'caption',
      font_family: 'Noto Sans CJK SC',
      font_size: 32,
      bold: false,
      italic: false,
      color: '#FFFFFF',
      opacity: 1,
      outline_color: '#000000',
      outline_width: 1,
      shadow: 0,
      bg_enabled: true,
      bg_color: '#000000',
      bg_opacity: 0.65,
      align: 'center',
      pos_x: 50,
      pos_y: 88,
    },
    outline_caption: {
      label: '无底框描边字幕',
      kind: 'caption',
      font_family: 'Noto Sans CJK SC',
      font_size: 34,
      bold: true,
      italic: false,
      color: '#FFFFFF',
      opacity: 1,
      outline_color: '#000000',
      outline_width: 3,
      shadow: 2,
      bg_enabled: false,
      bg_color: '#000000',
      bg_opacity: 0.5,
      align: 'center',
      pos_x: 50,
      pos_y: 88,
    },
  };

  // 自动配乐风格选项与标签映射
  const BGM_STYLES = {
    auto: '智能匹配作品气质 (Auto)',
    guofeng_bamboo: '东方雅韵 · 竹韵轻音',
    modern_arch: '现代建筑 · 极简钢琴',
    nature_park: '生态景观 · 自然舒缓',
    cinematic_epic: '宏大鸟瞰 · 电影氛围',
  };

  // 9 种片间转场效果定义（与后端 FFmpeg 4.2.4 滤镜严格对齐）
  const TRANSITION_OPTIONS = [
    { value: 'none', label: '✕ 无（直接拼接）', short: '', overlap: false },
    { value: 'crossfade', label: '✦ 平滑叠化（推荐）', short: '✦ 叠化', overlap: true },
    { value: 'fade_black', label: '◐ 黑场淡入淡出', short: '◐ 黑场', overlap: false },
    { value: 'fade_white', label: '☀ 闪白炫光过渡', short: '☀ 闪白', overlap: false },
    { value: 'blur_fade', label: '◎ 失焦模糊叠化', short: '◎ 模糊', overlap: true },
    { value: 'slide_left', label: '⬅ 向左滑入', short: '⬅ 左滑', overlap: true },
    { value: 'slide_right', label: '➡ 向右滑入', short: '➡ 右滑', overlap: true },
    { value: 'slide_up', label: '⬆ 向上推入', short: '⬆ 上推', overlap: true },
    { value: 'slide_down', label: '⬇ 向下推入', short: '⬇ 下推', overlap: true },
  ];
  const OVERLAP_TRANSITIONS = new Set(TRANSITION_OPTIONS.filter((o) => o.overlap).map((o) => o.value));
  const TRANSITION_MAP = Object.fromEntries(TRANSITION_OPTIONS.map((o) => [o.value, o]));

  const st = {
    project: null,
    editor: null,
    dirty: false,
    selectedClipId: null,
    selectedSubId: null,
    inspTab: 'clip',
    playhead: 0,
    isPlaying: false,
    muted: false,
    showGuides: false,
    zoom: 1,
    bgmStyle: 'auto',
    batchTransition: 'crossfade',
    batchTransDur: 0.6,
    exportTask: null,
    rafId: null,
    lastTs: 0,
    currentVideoUrl: '',
    dragSub: null,
    resizeObs: null,
    rec: { active: false, recorder: null, stream: null, chunks: [], startAt: 0, timerId: null, elapsed: 0 },
  };

  function uid(prefix) {
    return prefix + '_' + Math.random().toString(36).slice(2, 8) + Date.now().toString(36).slice(-3);
  }

  function clamp(v, min, max) {
    const n = Number(v);
    if (Number.isNaN(n)) return min;
    return Math.min(max, Math.max(min, n));
  }

  function esc(str) {
    return typeof S().esc === 'function' ? S().esc(str) : String(str ?? '').replace(/[&<>"']/g, (m) => ({
      '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
    }[m]));
  }

  function mediaUrl(url) {
    if (!url) return '';
    return typeof S().mediaUrl === 'function' ? S().mediaUrl(url) : url;
  }

  function fmtSec(sec) {
    if (typeof S().fmtSec === 'function') return S().fmtSec(sec);
    const v = Math.max(0, Number(sec) || 0);
    const m = Math.floor(v / 60);
    const s = (v % 60).toFixed(1).padStart(4, '0');
    return `${String(m).padStart(2, '0')}:${s}`;
  }
  function fmtBytes(bytes) {
    const b = Number(bytes) || 0;
    if (b < 1024) return b + ' B';
    if (b < 1024 * 1024) return (b / 1024).toFixed(1) + ' KB';
    return (b / (1024 * 1024)).toFixed(2) + ' MB';
  }

  function hexToRgba(hex, opacity) {
    const clean = String(hex || '#000000').replace('#', '');
    const full = clean.length === 3
      ? clean.split('').map((c) => c + c).join('')
      : clean.padEnd(6, '0').slice(0, 6);
    const r = parseInt(full.slice(0, 2), 16) || 0;
    const g = parseInt(full.slice(2, 4), 16) || 0;
    const b = parseInt(full.slice(4, 6), 16) || 0;
    return `rgba(${r}, ${g}, ${b}, ${clamp(opacity ?? 1, 0, 1)})`;
  }

  function normalizeClip(c) {
    const dur = Number(c.duration) > 0 ? Number(c.duration) : 5;
    const rawVol = (c.volume !== undefined && c.volume !== null) ? Number(c.volume) : 1;
    return {
      id: c.id || uid('clip'),
      node_id: c.node_id || '',
      title: c.title || c.filename || '未命名片段',
      video_url: c.video_url || '',
      filename: c.filename || '',
      enabled: c.enabled !== false,
      trim_start: clamp(c.trim_start ?? 0, 0, dur),
      trim_end: Number(c.trim_end) > 0 ? clamp(c.trim_end, 0, dur) : dur,
      duration: dur,
      speed: clamp(c.speed ?? 1, 0.5, 2.0),
      volume: clamp(rawVol, 0, 2.0),
      transition: c.transition || 'none',
      transition_duration: clamp(c.transition_duration ?? 0.6, 0.2, 2.0),
    };
  }

  function normalizeSub(s) {
    return {
      id: s.id || uid('sub'),
      kind: s.kind || 'caption',
      text: s.text ?? '',
      start: Math.max(0, Number(s.start) || 0),
      end: Math.max(0.2, Number(s.end) || 3),
      font_family: s.font_family || 'Noto Sans CJK SC',
      font_size: Math.round(clamp(s.font_size ?? 32, 12, 140)),
      bold: Boolean(s.bold),
      italic: Boolean(s.italic),
      color: s.color || '#FFFFFF',
      opacity: clamp(s.opacity ?? 1, 0, 1),
      outline_color: s.outline_color || '#000000',
      outline_width: clamp(s.outline_width ?? 2, 0, 10),
      shadow: clamp(s.shadow ?? 1, 0, 8),
      bg_enabled: Boolean(s.bg_enabled),
      bg_color: s.bg_color || '#000000',
      bg_opacity: clamp(s.bg_opacity ?? 0.5, 0, 1),
      align: s.align || 'center',
      pos_x: clamp(s.pos_x ?? 50, 0, 100),
      pos_y: clamp(s.pos_y ?? 88, 0, 100),
      fade_in_ms: Math.round(clamp(s.fade_in_ms ?? 200, 0, 3000)),
      fade_out_ms: Math.round(clamp(s.fade_out_ms ?? 200, 0, 3000)),
    };
  }

  function normalizeVoiceover(v) {
    if (!v || !v.url) return null;
    const rawVol = (v.volume !== undefined && v.volume !== null) ? Number(v.volume) : 1.0;
    return {
      url: v.url,
      filename: v.filename || '旁白配音',
      volume: clamp(rawVol, 0, 2.0),
      delay_sec: Math.max(0, Number(v.delay_sec) || 0),
      enabled: v.enabled !== false,
    };
  }

  function cloneEditorFromProject(project) {
    const raw = (project && project.editor) || {};
    const rawBgmVol = raw.bgm && raw.bgm.volume !== undefined && raw.bgm.volume !== null
      ? Number(raw.bgm.volume) : 0.35;
    return {
      width: raw.width || 1280,
      height: raw.height || 720,
      fps: raw.fps || 24,
      clips: Array.isArray(raw.clips) ? raw.clips.map(normalizeClip) : [],
      subtitles: Array.isArray(raw.subtitles) ? raw.subtitles.map(normalizeSub) : [],
      bgm: raw.bgm && raw.bgm.url ? {
        url: raw.bgm.url,
        filename: raw.bgm.filename || '背景音乐',
        volume: clamp(rawBgmVol, 0, 2.0),
        fade_out: raw.bgm.fade_out !== false,
        style: raw.bgm.style || '',
        auto_generated: Boolean(raw.bgm.auto_generated),
      } : null,
      voiceover: normalizeVoiceover(raw.voiceover),
      exports: Array.isArray(raw.exports) ? raw.exports.slice() : [],
    };
  }

  function clipEffMetrics(clip) {
    const rawDur = clip.duration > 0 ? clip.duration : 5;
    const tStart = clamp(clip.trim_start, 0, Math.max(0, rawDur - 0.1));
    const tEnd = clip.trim_end > tStart ? Math.min(rawDur, clip.trim_end) : rawDur;
    const speed = clamp(clip.speed, 0.5, 2.0);
    const effDur = Math.max(0.1, (tEnd - tStart) / speed);
    const transDur = clamp(clip.transition_duration, 0.2, 2.0);
    return { tStart, tEnd, rawDur, speed, effDur, transDur };
  }

  function computeTimeline() {
    const ed = st.editor || { clips: [], subtitles: [] };
    const enabled = ed.clips.filter((c) => c.enabled && c.video_url);
    const segments = [];
    let cursor = 0;

    for (let i = 0; i < enabled.length; i++) {
      const clip = enabled[i];
      const m = clipEffMetrics(clip);
      let overlap = 0;
      if (i > 0) {
        const prev = segments[i - 1];
        if (OVERLAP_TRANSITIONS.has(prev.clip.transition)) {
          overlap = Math.min(prev.transDur, prev.effDur * 0.4, m.effDur * 0.4);
        }
      }
      const tlStart = Math.max(0, cursor - overlap);
      const tlEnd = tlStart + m.effDur;
      segments.push({
        index: i,
        clip,
        tStart: m.tStart,
        tEnd: m.tEnd,
        speed: m.speed,
        effDur: m.effDur,
        transDur: m.transDur,
        tlStart,
        tlEnd,
        overlapPrev: overlap,
      });
      cursor = tlEnd;
    }

    const videoDuration = cursor;
    const maxSubEnd = ed.subtitles.reduce((mx, s) => Math.max(mx, Number(s.end) || 0), 0);
    const totalDuration = Math.max(videoDuration, maxSubEnd, 5);
    return { segments, videoDuration, totalDuration };
  }
  function findActiveSegment(segments, t) {
    if (!segments.length) return null;
    for (let i = segments.length - 1; i >= 0; i--) {
      if (t >= segments[i].tlStart && t <= segments[i].tlEnd) return segments[i];
    }
    return t < segments[0].tlStart ? segments[0] : segments[segments.length - 1];
  }

  function calcTransitionState(segments, t) {
    let fadeColor = '#000';
    let fadeOpacity = 0;
    let opacity = 1;
    let blurPx = 0;
    let transform = 'none';
    let label = '直接拼接';

    for (let i = 0; i < segments.length - 1; i++) {
      const seg = segments[i];
      const next = segments[i + 1];
      const kind = seg.clip.transition || 'none';
      if (kind === 'fade_black' || kind === 'fade_white') {
        const half = Math.min(seg.transDur / 2, seg.effDur * 0.4, next.effDur * 0.4);
        const name = kind === 'fade_white' ? '闪白' : '黑场';
        fadeColor = kind === 'fade_white' ? '#fff' : '#000';
        if (t >= seg.tlEnd - half && t <= seg.tlEnd) {
          fadeOpacity = clamp((t - (seg.tlEnd - half)) / half, 0, 1);
          label = `转场中：${name}淡出`;
        } else if (t > next.tlStart && t <= next.tlStart + half) {
          fadeOpacity = clamp(1 - (t - next.tlStart) / half, 0, 1);
          label = `转场中：${name}淡入`;
        }
      } else if (OVERLAP_TRANSITIONS.has(kind) && next.overlapPrev > 0 && t >= next.tlStart && t <= seg.tlEnd) {
        const ratio = clamp((t - next.tlStart) / next.overlapPrev, 0, 1);
        const ease = 1 - Math.pow(1 - ratio, 2);
        const info = TRANSITION_MAP[kind];
        label = `转场中：${info ? info.label.replace(/^[^\s]+\s*/, '') : kind} (${Math.round(ratio * 100)}%)`;
        if (kind === 'crossfade') {
          opacity = 0.55 + 0.45 * Math.abs(ratio * 2 - 1);
        } else if (kind === 'blur_fade') {
          opacity = 0.65 + 0.35 * Math.abs(ratio * 2 - 1);
          blurPx = (1 - Math.abs(ratio * 2 - 1)) * 10;
        } else if (kind === 'slide_left') {
          transform = `translateX(${((1 - ease) * 100).toFixed(1)}%)`;
        } else if (kind === 'slide_right') {
          transform = `translateX(${(-(1 - ease) * 100).toFixed(1)}%)`;
        } else if (kind === 'slide_up') {
          transform = `translateY(${((1 - ease) * 100).toFixed(1)}%)`;
        } else if (kind === 'slide_down') {
          transform = `translateY(${(-(1 - ease) * 100).toFixed(1)}%)`;
        }
      }
    }
    return { fadeColor, fadeOpacity, opacity, blurPx, transform, label };
  }

  function buildSubTextShadow(sub, scale) {
    const shadows = [];
    const ow = Math.max(0, sub.outline_width * scale);
    if (ow > 0.15) {
      const oc = sub.outline_color || '#000000';
      const dirs = [[-1, -1], [0, -1], [1, -1], [-1, 0], [1, 0], [-1, 1], [0, 1], [1, 1]];
      for (const [dx, dy] of dirs) {
        shadows.push(`${(dx * ow).toFixed(2)}px ${(dy * ow).toFixed(2)}px 0 ${oc}`);
      }
    }
    const sh = Math.max(0, sub.shadow * scale);
    if (sh > 0.15) {
      shadows.push(`${sh.toFixed(2)}px ${(sh * 1.2).toFixed(2)}px ${(sh * 1.6).toFixed(2)}px rgba(0,0,0,0.78)`);
    }
    return shadows.length ? shadows.join(', ') : 'none';
  }

  function calcSubFadeAlpha(sub, t) {
    let alpha = 1;
    const fi = Math.max(0, sub.fade_in_ms || 0) / 1000;
    const fo = Math.max(0, sub.fade_out_ms || 0) / 1000;
    if (fi > 0 && t - sub.start < fi) {
      alpha = Math.min(alpha, clamp((t - sub.start) / fi, 0, 1));
    }
    if (fo > 0 && sub.end - t < fo) {
      alpha = Math.min(alpha, clamp((sub.end - t) / fo, 0, 1));
    }
    return alpha;
  }

  function renderOverlaySubtitles() {
    const overlay = document.getElementById('ed-sub-overlay');
    const canvas = document.getElementById('ed-canvas-16x9');
    if (!overlay || !canvas || !st.editor) return;

    const h = canvas.clientHeight || 360;
    const scale = h / 720;
    const t = st.playhead;
    const visible = st.editor.subtitles.filter((s) => t >= s.start && t <= s.end);

    if (!visible.length) {
      overlay.innerHTML = '';
      return;
    }

    overlay.innerHTML = visible.map((sub) => {
      const isSel = sub.id === st.selectedSubId;
      const fontFamily = sub.font_family === 'Noto Serif CJK SC'
        ? '"Noto Serif CJK SC", "Songti SC", "SimSun", serif'
        : '"Noto Sans CJK SC", "PingFang SC", "Microsoft YaHei", sans-serif';
      const fs = Math.max(8, sub.font_size * scale).toFixed(2);
      const fadeAlpha = calcSubFadeAlpha(sub, t);
      const color = hexToRgba(sub.color, sub.opacity * fadeAlpha);
      const bg = sub.bg_enabled
        ? `background:${hexToRgba(sub.bg_color, sub.bg_opacity * fadeAlpha)};padding:${Math.max(2, 4 * scale).toFixed(1)}px ${Math.max(4, 10 * scale).toFixed(1)}px;`
        : '';
      const tx = sub.align === 'left' ? '0%' : (sub.align === 'right' ? '-100%' : '-50%');
      const shadowCss = buildSubTextShadow(sub, scale);
      const style = [
        `left:${sub.pos_x}%`,
        `top:${sub.pos_y}%`,
        `transform:translate(${tx}, -50%)`,
        `font-family:${fontFamily}`,
        `font-size:${fs}px`,
        `font-weight:${sub.bold ? 700 : 400}`,
        `font-style:${sub.italic ? 'italic' : 'normal'}`,
        `color:${color}`,
        `text-align:${sub.align || 'center'}`,
        `text-shadow:${shadowCss}`,
        bg,
      ].join(';');
      const badge = isSel ? `<span class="ed-drag-badge">X:${sub.pos_x.toFixed(1)}% Y:${sub.pos_y.toFixed(1)}%</span>` : '';
      return `<div class="ed-sub-node ${isSel ? 'selected' : ''}" data-sub-id="${esc(sub.id)}" style="${style}">${badge}${esc(sub.text || '(空字幕)')}</div>`;
    }).join('');
  }
  function syncMediaToPlayhead(seekVideo) {
    const { segments, videoDuration, totalDuration } = computeTimeline();
    const vid = document.getElementById('ed-video-el');
    const bgmEl = document.getElementById('ed-bgm-el');
    const fadeEl = document.getElementById('ed-fade-overlay');
    const emptyEl = document.getElementById('ed-empty-canvas');
    const seg = findActiveSegment(segments, st.playhead);

    if (emptyEl) emptyEl.classList.toggle('hidden', Boolean(seg));
    if (vid) {
      if (!seg) {
        vid.pause();
        if (st.currentVideoUrl) {
          vid.removeAttribute('src');
          vid.load();
          st.currentVideoUrl = '';
        }
      } else {
        const targetUrl = mediaUrl(seg.clip.video_url);
        const clipTime = clamp(seg.tStart + (st.playhead - seg.tlStart) * seg.speed, seg.tStart, seg.tEnd);
        vid.playbackRate = seg.speed;
        vid.muted = st.muted;
        vid.volume = st.muted ? 0 : clamp(seg.clip.volume, 0, 1);

        if (st.currentVideoUrl !== targetUrl) {
          st.currentVideoUrl = targetUrl;
          vid.src = targetUrl;
          const onReady = () => {
            try { vid.currentTime = clipTime; } catch (_) {}
            vid.playbackRate = seg.speed;
            if (st.isPlaying) vid.play().catch(() => {});
          };
          vid.addEventListener('loadedmetadata', onReady, { once: true });
        } else {
          if (seekVideo || Math.abs(vid.currentTime - clipTime) > 0.35) {
            try { vid.currentTime = clipTime; } catch (_) {}
          }
          if (st.isPlaying && vid.paused && st.playhead <= videoDuration) {
            vid.play().catch(() => {});
          } else if (!st.isPlaying && !vid.paused) {
            vid.pause();
          }
        }
      }
    }

    const tr = calcTransitionState(segments, st.playhead);
    if (fadeEl) {
      fadeEl.style.background = tr.fadeColor;
      fadeEl.style.opacity = String(tr.fadeOpacity);
    }
    if (vid) {
      vid.style.opacity = String(tr.opacity);
      vid.style.filter = tr.blurPx > 0.1 ? `blur(${tr.blurPx.toFixed(1)}px)` : 'none';
      vid.style.transform = tr.transform || 'none';
    }

    const stageInfo = document.getElementById('ed-stage-status');
    if (stageInfo) {
      const clipName = seg ? esc(seg.clip.title) : '无启用视频片段';
      stageInfo.innerHTML = `<span>当前片段：<strong>${clipName}</strong></span><span>${esc(tr.label)}</span>`;
    }

    const voEl = document.getElementById('ed-vo-el');
    const vo = st.editor && st.editor.voiceover;
    let voDucking = false;
    if (voEl && vo && vo.url && vo.enabled !== false) {
      const voUrl = mediaUrl(vo.url);
      if (voEl.dataset.src !== voUrl) {
        voEl.dataset.src = voUrl;
        voEl.src = voUrl;
      }
      const voTime = st.playhead - (Number(vo.delay_sec) || 0);
      const withinVo = voTime >= 0 && (!Number.isFinite(voEl.duration) || voEl.duration <= 0 || voTime < voEl.duration);
      voEl.volume = st.muted ? 0 : clamp(vo.volume, 0, 1);
      if (withinVo) {
        voDucking = true;
        if (seekVideo || Math.abs(voEl.currentTime - voTime) > 0.35) {
          try { voEl.currentTime = voTime; } catch (_) {}
        }
        if (st.isPlaying && voEl.paused) voEl.play().catch(() => {});
        if (!st.isPlaying && !voEl.paused) voEl.pause();
      } else if (!voEl.paused) {
        voEl.pause();
      }
    } else if (voEl && !voEl.paused) {
      voEl.pause();
    }

    if (bgmEl && st.editor && st.editor.bgm && st.editor.bgm.url) {
      const bgmUrl = mediaUrl(st.editor.bgm.url);
      if (bgmEl.dataset.src !== bgmUrl) {
        bgmEl.dataset.src = bgmUrl;
        bgmEl.src = bgmUrl;
      }
      let bgmVol = st.muted ? 0 : clamp(st.editor.bgm.volume, 0, 1);
      if (voDucking) bgmVol *= 0.55;
      if (st.editor.bgm.fade_out && videoDuration > 1.5 && st.playhead > videoDuration - 1.5) {
        bgmVol *= clamp((videoDuration - st.playhead) / 1.5, 0, 1);
      }
      bgmEl.volume = clamp(bgmVol, 0, 1);
      if (seekVideo && bgmEl.readyState >= 1 && bgmEl.duration > 0) {
        try { bgmEl.currentTime = st.playhead % bgmEl.duration; } catch (_) {}
      }
      if (st.isPlaying && bgmEl.paused) bgmEl.play().catch(() => {});
      if (!st.isPlaying && !bgmEl.paused) bgmEl.pause();
    } else if (bgmEl && !bgmEl.paused) {
      bgmEl.pause();
    }

    updatePlayheadDom(totalDuration);
    renderOverlaySubtitles();
  }

  function updatePlayheadDom(totalDuration) {
    const tc = document.getElementById('ed-timecode');
    if (tc) tc.textContent = `${fmtSec(st.playhead)} / ${fmtSec(totalDuration)}`;
    const ph = document.getElementById('ed-playhead');
    if (ph) {
      const pct = totalDuration > 0 ? clamp((st.playhead / totalDuration) * 100, 0, 100) : 0;
      ph.style.left = pct + '%';
    }
  }

  function stepPlayback(ts) {
    if (!st.isPlaying) return;
    if (!st.lastTs) st.lastTs = ts;
    const dt = Math.min(0.1, (ts - st.lastTs) / 1000);
    st.lastTs = ts;

    const { totalDuration } = computeTimeline();
    st.playhead += dt;
    if (st.playhead >= totalDuration) {
      st.playhead = totalDuration;
      stopPlayback();
      syncMediaToPlayhead(true);
      return;
    }
    syncMediaToPlayhead(false);
    st.rafId = requestAnimationFrame(stepPlayback);
  }

  function startPlayback() {
    const { totalDuration } = computeTimeline();
    if (st.playhead >= totalDuration - 0.05) st.playhead = 0;
    st.isPlaying = true;
    st.lastTs = 0;
    const btn = document.getElementById('ed-play-btn');
    if (btn) btn.textContent = '⏸ 暂停';
    syncMediaToPlayhead(true);
    st.rafId = requestAnimationFrame(stepPlayback);
  }

  function stopPlayback() {
    st.isPlaying = false;
    if (st.rafId) cancelAnimationFrame(st.rafId);
    st.rafId = null;
    const btn = document.getElementById('ed-play-btn');
    if (btn) btn.textContent = '▶ 播放';
    const vid = document.getElementById('ed-video-el');
    if (vid && !vid.paused) vid.pause();
    const bgmEl = document.getElementById('ed-bgm-el');
    if (bgmEl && !bgmEl.paused) bgmEl.pause();
    const voEl = document.getElementById('ed-vo-el');
    if (voEl && !voEl.paused) voEl.pause();
  }

  function seekTo(sec) {
    const { totalDuration } = computeTimeline();
    st.playhead = clamp(sec, 0, totalDuration);
    syncMediaToPlayhead(true);
  }
  function markDirty(flag = true) {
    st.dirty = flag;
    const dot = document.getElementById('ed-dirty-dot');
    if (dot) dot.classList.toggle('hidden', !flag);
  }

  function toast(msg, type) {
    if (typeof S().toast === 'function') S().toast(msg, type);
  }

  async function saveEditor(silent = false) {
    if (!st.project || !st.editor) return;
    const payload = {
      width: st.editor.width || 1280,
      height: st.editor.height || 720,
      fps: st.editor.fps || 24,
      clips: st.editor.clips,
      subtitles: st.editor.subtitles,
      bgm: st.editor.bgm,
      voiceover: st.editor.voiceover,
      exports: st.editor.exports || [],
    };
    const res = await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload),
    });
    if (res && res.editor) {
      st.project = res;
    } else if (res && res.clips) {
      st.project.editor = res;
    }
    markDirty(false);
    if (!silent) toast('剪辑工程已保存', 'ok');
  }

  async function generateAutoBgm() {
    if (!st.project) return;
    const btn = document.getElementById('ed-auto-bgm-btn');
    if (btn) btn.disabled = true;
    try {
      const { videoDuration } = computeTimeline();
      const res = await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor/auto-bgm`, {
        method: 'POST',
        body: { style: st.bgmStyle || 'auto', duration: Math.max(5, videoDuration || 12) },
      });
      await S().refreshProject();
      const label = (res && res.style_label) || BGM_STYLES[res?.style] || '氛围配乐';
      toast(`已自动生成「${label}」背景音乐，可直接播放试听`, 'ok');
    } catch (e) {
      toast('自动配乐失败：' + e.message, 'err');
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  async function uploadVoiceoverFile(file, filenameOverride) {
    if (!file || !st.project) return;
    const fd = new FormData();
    fd.append('file', file, filenameOverride || file.name || 'voiceover.webm');
    try {
      await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor/upload-voiceover`, {
        method: 'POST',
        body: fd,
      });
      await S().refreshProject();
      toast('旁白配音已上传并加载到时间轴', 'ok');
    } catch (e) {
      toast('上传旁白失败：' + e.message, 'err');
    }
  }

  function stopVoiceoverRecorder(upload) {
    if (st.rec.timerId) {
      clearInterval(st.rec.timerId);
      st.rec.timerId = null;
    }
    const r = st.rec.recorder;
    st.rec.active = false;
    if (r && r.state !== 'inactive') {
      r._shouldUpload = upload;
      try { r.stop(); } catch (_) {}
    } else if (st.rec.stream) {
      st.rec.stream.getTracks().forEach((tr) => tr.stop());
      st.rec.stream = null;
    }
  }

  async function toggleRecordVoiceover() {
    if (st.rec.active) {
      stopVoiceoverRecorder(true);
      renderTimelineOnly();
      return;
    }
    if (!navigator.mediaDevices || !navigator.mediaDevices.getUserMedia || typeof MediaRecorder === 'undefined') {
      toast('当前环境不支持浏览器直录（需 HTTPS/localhost 或麦克风权限），请点击「上传旁白音频」导入文件', 'warn');
      return;
    }
    try {
      const stream = await navigator.mediaDevices.getUserMedia({ audio: true });
      const mime = MediaRecorder.isTypeSupported('audio/webm;codecs=opus') ? 'audio/webm;codecs=opus' : '';
      const recorder = mime ? new MediaRecorder(stream, { mimeType: mime }) : new MediaRecorder(stream);
      st.rec.stream = stream;
      st.rec.recorder = recorder;
      st.rec.chunks = [];
      st.rec.elapsed = 0;
      st.rec.startAt = Date.now();
      st.rec.active = true;
      recorder._shouldUpload = true;

      recorder.ondataavailable = (ev) => {
        if (ev.data && ev.data.size > 0) st.rec.chunks.push(ev.data);
      };
      recorder.onstop = async () => {
        stream.getTracks().forEach((tr) => tr.stop());
        st.rec.stream = null;
        if (recorder._shouldUpload && st.rec.chunks.length) {
          const blob = new Blob(st.rec.chunks, { type: recorder.mimeType || 'audio/webm' });
          const ext = (recorder.mimeType || '').includes('mp4') ? 'm4a' : 'webm';
          await uploadVoiceoverFile(blob, `voiceover_${Date.now()}.${ext}`);
        }
      };
      recorder.start(250);
      st.rec.timerId = setInterval(() => {
        st.rec.elapsed = (Date.now() - st.rec.startAt) / 1000;
        const btn = document.getElementById('ed-record-vo-btn');
        if (btn && st.rec.active) btn.textContent = `⏹ 停止并上传 (${st.rec.elapsed.toFixed(1)}s)`;
      }, 200);
      renderTimelineOnly();
    } catch (e) {
      st.rec.active = false;
      toast('无法启动录音：' + (e.message || '请检查麦克风权限或使用「上传旁白音频」'), 'warn');
    }
  }

  async function syncFromDesigns() {
    if (!st.project) return;
    stopPlayback();
    try {
      await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor/sync-from-designs`, {
        method: 'POST',
      });
      await S().refreshProject();
      markDirty(false);
      toast('已从 Step 3 同步最新视频与解说字幕', 'ok');
    } catch (e) {
      toast('同步失败：' + e.message, 'err');
    }
  }

  async function uploadClipFile(file) {
    if (!file || !st.project) return;
    const fd = new FormData();
    fd.append('file', file);
    try {
      await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor/upload-clip`, {
        method: 'POST',
        body: fd,
      });
      await S().refreshProject();
      toast('补充视频片段已上传并加入时间轴', 'ok');
    } catch (e) {
      toast('上传视频失败：' + e.message, 'err');
    }
  }

  async function uploadBgmFile(file) {
    if (!file || !st.project) return;
    const fd = new FormData();
    fd.append('file', file);
    try {
      await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor/upload-bgm`, {
        method: 'POST',
        body: fd,
      });
      await S().refreshProject();
      toast('背景音乐已上传', 'ok');
    } catch (e) {
      toast('上传 BGM 失败：' + e.message, 'err');
    }
  }

  async function startExport() {
    if (!st.project || !st.editor) return;
    const enabledCount = st.editor.clips.filter((c) => c.enabled && c.video_url).length;
    if (!enabledCount) {
      toast('请至少保留并启用一个视频片段后再导出', 'warn');
      return;
    }
    try {
      if (st.dirty) await saveEditor(true);
      const res = await S().api(`/api/projects/${encodeURIComponent(st.project.id)}/editor/export`, {
        method: 'POST',
      });
      const taskId = res && (res.task_id || (res.task && res.task.id));
      if (!taskId) throw new Error('未返回导出任务 ID');
      st.inspTab = 'export';
      st.exportTask = { id: taskId, status: 'queued', progress: 0, detail: '正在排队等待渲染...' };
      renderInspectorOnly();
      renderToolbarProgress();

      await S().pollTask(taskId, (t) => {
        st.exportTask = {
          ...t,
          id: taskId,
          status: t.status,
          progress: t.progress || 0,
          detail: t.detail || t.progress_detail || t.stage_label || '正在合成成片...',
          error: t.error || '',
        };
        renderToolbarProgress();
        if (st.inspTab === 'export') renderInspectorOnly();
      });

      await S().refreshProject();
      st.inspTab = 'export';
      st.exportTask = null;
      render(S().state.currentProject);
      toast('高清成片导出成功！可在右侧「导出成品」播放或下载', 'ok');
    } catch (e) {
      st.exportTask = { status: 'failed', progress: 0, detail: e.message || '导出失败', error: e.message };
      renderToolbarProgress();
      if (st.inspTab === 'export') renderInspectorOnly();
      toast('导出失败：' + e.message, 'err');
    }
  }

  function addSubtitle(kind) {
    if (!st.editor) return;
    const { totalDuration } = computeTimeline();
    const start = clamp(st.playhead, 0, Math.max(0, totalDuration - 0.5));
    const end = clamp(start + (kind === 'title' ? 3.5 : 4.0), start + 0.5, totalDuration + 5);
    const presetKey = kind === 'title' ? 'gold_title' : (kind === 'badge' ? 'teal_badge' : 'outline_caption');
    const base = SUB_PRESETS[presetKey];
    const defaultText = kind === 'title' ? '作品主标题' : (kind === 'badge' ? '细节展示' : '请输入解说字幕文本');
    const item = normalizeSub({ ...base, id: uid('sub'), kind, text: defaultText, start, end });
    st.editor.subtitles.push(item);
    st.selectedSubId = item.id;
    st.inspTab = 'sub';
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    renderOverlaySubtitles();
  }
  function duplicateSub(id) {
    const src = st.editor.subtitles.find((s) => s.id === id);
    if (!src) return;
    const copy = normalizeSub({
      ...src,
      id: uid('sub'),
      start: src.end,
      end: src.end + Math.max(1, src.end - src.start),
      text: src.text + ' (副本)',
    });
    st.editor.subtitles.push(copy);
    st.selectedSubId = copy.id;
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    renderOverlaySubtitles();
  }

  function deleteSub(id) {
    st.editor.subtitles = st.editor.subtitles.filter((s) => s.id !== id);
    if (st.selectedSubId === id) {
      st.selectedSubId = st.editor.subtitles[0] ? st.editor.subtitles[0].id : null;
    }
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    renderOverlaySubtitles();
  }

  function applyPreset(presetKey) {
    const sub = st.editor.subtitles.find((s) => s.id === st.selectedSubId);
    const p = SUB_PRESETS[presetKey];
    if (!sub || !p) return;
    Object.assign(sub, {
      kind: p.kind,
      font_family: p.font_family,
      font_size: p.font_size,
      bold: p.bold,
      italic: p.italic,
      color: p.color,
      opacity: p.opacity,
      outline_color: p.outline_color,
      outline_width: p.outline_width,
      shadow: p.shadow,
      bg_enabled: p.bg_enabled,
      bg_color: p.bg_color,
      bg_opacity: p.bg_opacity,
      align: p.align,
      pos_x: p.pos_x,
      pos_y: p.pos_y,
    });
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    renderOverlaySubtitles();
    toast(`已套用「${p.label}」模板`, 'ok');
  }

  function moveClip(id, dir) {
    const arr = st.editor.clips;
    const idx = arr.findIndex((c) => c.id === id);
    const next = idx + dir;
    if (idx < 0 || next < 0 || next >= arr.length) return;
    [arr[idx], arr[next]] = [arr[next], arr[idx]];
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    syncMediaToPlayhead(true);
  }

  function deleteClip(id) {
    st.editor.clips = st.editor.clips.filter((c) => c.id !== id);
    if (st.selectedClipId === id) {
      st.selectedClipId = st.editor.clips[0] ? st.editor.clips[0].id : null;
    }
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    syncMediaToPlayhead(true);
  }

  function applyBatchTransition(kind, duration) {
    if (!st.editor || !Array.isArray(st.editor.clips) || !st.editor.clips.length) return;
    const validKind = TRANSITION_MAP[kind] ? kind : 'none';
    const dur = clamp(duration, 0.2, 1.5);
    const enabledIds = st.editor.clips.filter((c) => c.enabled && c.video_url).map((c) => c.id);
    const targetIds = enabledIds.length ? enabledIds : st.editor.clips.map((c) => c.id);
    const lastId = targetIds[targetIds.length - 1];
    const targetSet = new Set(targetIds);

    st.editor.clips.forEach((c) => {
      if (!targetSet.has(c.id) || c.id === lastId) {
        c.transition = 'none';
      } else {
        c.transition = validKind;
        c.transition_duration = dur;
      }
    });
    st.batchTransition = validKind;
    st.batchTransDur = dur;
    markDirty(true);
    renderTimelineOnly();
    renderInspectorOnly();
    syncMediaToPlayhead(false);
    const lbl = TRANSITION_MAP[validKind]?.label || validKind;
    toast(`已将前 ${Math.max(0, targetIds.length - 1)} 段片尾转场批量设为「${lbl}」(${dur.toFixed(1)}s)`, 'ok');
  }

  function renderToolbarHtml() {
    const { videoDuration } = computeTimeline();
    const clips = st.editor.clips || [];
    const enabledCount = clips.filter((c) => c.enabled && c.video_url).length;
    const subsCount = (st.editor.subtitles || []).length;
    const pName = st.project ? esc(st.project.name || '未命名设计工程') : '未选择工程';

    return `
      <div class="ed-toolbar">
        <div class="ed-toolbar-left">
          <span class="ed-title-badge">🎬 Step 4 离线视频剪辑与字幕工作台</span>
          <span class="ed-meta-chip">${pName}</span>
          <span class="ed-meta-chip" id="ed-summary-chip">有效片段 ${enabledCount}/${clips.length} · 字幕 ${subsCount} 条 · 成片 ${fmtSec(videoDuration)}</span>
          <span id="ed-dirty-dot" class="ed-dirty-dot ${st.dirty ? '' : 'hidden'}">● 未保存修改</span>
        </div>
        <div class="ed-toolbar-right">
          <span id="ed-toolbar-prog" class="ed-meta-chip hidden"></span>
          <button type="button" class="ed-btn" id="ed-sync-btn">🔄 从 Step 3 同步视频与字幕</button>
          <button type="button" class="ed-btn" id="ed-save-btn">💾 保存工程</button>
          <button type="button" class="ed-btn primary" id="ed-export-btn">🚀 导出合成高清成片 (MP4)</button>
        </div>
      </div>
    `;
  }

  function fmtEtaCN(sec) {
    if (typeof S().formatDurationCN === 'function') return S().formatDurationCN(sec);
    const s = Math.max(0, Math.round(Number(sec) || 0));
    if (s < 60) return `${s}秒`;
    return `${Math.floor(s / 60)}分${String(s % 60).padStart(2, '0')}秒`;
  }

  function renderToolbarProgress() {
    const el = document.getElementById('ed-toolbar-prog');
    if (!el) return;
    if (!st.exportTask) {
      el.classList.add('hidden');
      return;
    }
    el.classList.remove('hidden');
    const eta = Number(st.exportTask.eta_seconds) > 0 ? ` · 预计剩余 ${fmtEtaCN(st.exportTask.eta_seconds)}` : '';
    el.textContent = `渲染中 ${Math.round(st.exportTask.progress || 0)}% · ${st.exportTask.detail || ''}${eta}`;
  }

  function renderStageHtml() {
    return `
      <div class="ed-stage-card">
        <div class="ed-stage-head">
          <div id="ed-stage-status"><span>等待加载片段</span><span>—</span></div>
          <div class="ed-transport-group">
            <label style="display:inline-flex;align-items:center;gap:4px;cursor:pointer;">
              <input type="checkbox" id="ed-guides-chk" ${st.showGuides ? 'checked' : ''} /> 安全框参考线
            </label>
          </div>
        </div>
        <div class="ed-canvas-shell">
          <div class="ed-canvas-16x9" id="ed-canvas-16x9">
            <video id="ed-video-el" class="ed-video-el" playsinline preload="metadata"></video>
            <audio id="ed-bgm-el" loop preload="metadata"></audio>
            <audio id="ed-vo-el" preload="metadata"></audio>
            <div id="ed-fade-overlay" class="ed-fade-overlay"></div>
            <div id="ed-safe-guides" class="ed-safe-guides ${st.showGuides ? '' : 'hidden'}"></div>
            <div id="ed-sub-overlay" class="ed-sub-overlay"></div>
            <div id="ed-empty-canvas" class="ed-empty-canvas hidden">
              <div>暂无已启用的视频片段</div>
              <div style="font-size:11.5px;">点击顶部「从 Step 3 同步视频与字幕」或上传补充视频</div>
            </div>
          </div>
        </div>
        <div class="ed-transport">
          <div class="ed-transport-group">
            <button type="button" class="ed-btn sm" id="ed-head-btn" title="回到开头">⏮ 开头</button>
            <button type="button" class="ed-btn sm" id="ed-prev-clip-btn" title="上一段">◀ 上段</button>
            <button type="button" class="ed-btn primary sm" id="ed-play-btn">${st.isPlaying ? '⏸ 暂停' : '▶ 播放'}</button>
            <button type="button" class="ed-btn sm" id="ed-next-clip-btn" title="下一段">下段 ▶</button>
            <button type="button" class="ed-btn sm" id="ed-mute-btn">${st.muted ? '🔇 已静音' : '🔊 声音'}</button>
          </div>
          <div class="ed-transport-group">
            <span class="ed-timecode" id="ed-timecode">00:00.0 / 00:05.0</span>
          </div>
        </div>
      </div>
    `;
  }
  function buildRulerHtml(totalDuration) {
    const step = totalDuration <= 15 ? 1 : (totalDuration <= 45 ? 2 : 5);
    let ticks = '';
    for (let t = 0; t <= totalDuration; t += step) {
      const left = totalDuration > 0 ? (t / totalDuration) * 100 : 0;
      ticks += `<div class="ed-ruler-tick" style="left:${left.toFixed(2)}%">${t.toFixed(0)}s</div>`;
    }
    return ticks;
  }

  // 贪心泳道分配：同轨内时间重叠的字幕自动错行排布，防止遮挡
  function assignSubtitleLanes(items) {
    const sorted = items.slice().sort((a, b) => (a.start - b.start) || (a.end - b.end));
    const laneEnds = [];
    const placed = sorted.map((sub) => {
      let lane = laneEnds.findIndex((endT) => endT <= sub.start + 0.02);
      if (lane === -1) {
        lane = laneEnds.length;
        laneEnds.push(sub.end);
      } else {
        laneEnds[lane] = Math.max(laneEnds[lane], sub.end);
      }
      return { sub, lane };
    });
    return { placed, laneCount: Math.max(1, laneEnds.length) };
  }

  function renderSubTrackRowHtml(kind, label, emptyHint, subs, totalDuration) {
    const filtered = subs.filter((s) => (s.kind || 'caption') === kind);
    const { placed, laneCount } = assignSubtitleLanes(filtered);
    const laneHeight = filtered.length ? (laneCount * 30 + 6) : 32;
    const blocks = placed.map(({ sub, lane }) => {
      const left = clamp((sub.start / totalDuration) * 100, 0, 99);
      const width = Math.max(2, clamp(((sub.end - sub.start) / totalDuration) * 100, 1, 100 - left));
      const sel = sub.id === st.selectedSubId ? 'selected' : '';
      return `
        <div class="ed-sub-block kind-${esc(kind)} ${sel}" data-sub-id="${esc(sub.id)}"
             style="left:${left.toFixed(2)}%;width:${width.toFixed(2)}%;top:${lane * 30 + 3}px;height:26px;"
             title="${esc(sub.text)} (${sub.start.toFixed(1)}s ~ ${sub.end.toFixed(1)}s)">
          ${esc(sub.text || '(空)')}
        </div>
      `;
    }).join('');
    const emptyEl = `<div style="padding:7px 8px;font-size:11.5px;color:#64748b;pointer-events:none;">${esc(emptyHint)}</div>`;
    return `
      <div class="ed-track-row">
        <div class="ed-track-label"><span>${label}</span><span>${filtered.length} 条${laneCount > 1 ? ` · 自动分 ${laneCount} 行防重叠` : ''}</span></div>
        <div class="ed-track-lane sub-lane" data-sub-lane="1" style="height:${laneHeight}px;">${blocks || emptyEl}</div>
      </div>
    `;
  }

  function renderTimelineHtml() {
    const { segments, totalDuration } = computeTimeline();
    const clips = st.editor.clips || [];
    const subs = st.editor.subtitles || [];
    const bgm = st.editor.bgm;
    const vo = st.editor.voiceover;
    const phPct = totalDuration > 0 ? clamp((st.playhead / totalDuration) * 100, 0, 100) : 0;
    const voDelayPct = vo && vo.url ? clamp(((Number(vo.delay_sec) || 0) / totalDuration) * 100, 0, 95) : 0;
    const voBlockHtml = vo && vo.url ? `
      <div class="ed-vo-block ${vo.enabled === false ? 'disabled' : ''}" style="left:${voDelayPct.toFixed(2)}%;right:2px;" title="${esc(vo.filename)}">
        <span>🎙 ${esc(vo.filename || '旁白配音')}</span>
        <span style="opacity:0.75;">(起播 ${Number(vo.delay_sec || 0).toFixed(1)}s · 音量 ${Math.round((vo.volume ?? 1) * 100)}%)</span>
      </div>
    ` : '<div style="padding:7px;font-size:11.5px;color:#64748b;">暂无旁白配音，可上传或现场录制</div>';

    const bgmStyleOpts = Object.entries(BGM_STYLES).map(([k, lbl]) => `
      <option value="${k}" ${st.bgmStyle === k ? 'selected' : ''}>${esc(lbl)}</option>
    `).join('');

    const clipBlocks = segments.map((seg, idx) => {
      const left = (seg.tlStart / totalDuration) * 100;
      const width = Math.max(2.5, ((seg.tlEnd - seg.tlStart) / totalDuration) * 100);
      const sel = seg.clip.id === st.selectedClipId ? 'selected' : '';
      const isLast = idx === segments.length - 1;
      const trInfo = TRANSITION_MAP[seg.clip.transition];
      const trShort = !isLast && trInfo && trInfo.short ? trInfo.short : '';
      return `
        <div class="ed-clip-block ${sel}" data-clip-id="${esc(seg.clip.id)}"
             style="left:${left.toFixed(2)}%;width:${width.toFixed(2)}%" title="${esc(seg.clip.title)}">
          <div style="font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;padding-right:${trShort ? '42px' : '0'};">${esc(seg.clip.title)}</div>
          <div class="ed-block-sub">${seg.effDur.toFixed(1)}s ${seg.speed !== 1 ? '· ' + seg.speed + 'x' : ''}</div>
          ${trShort ? `<button type="button" class="ed-trans-pill" data-trans-clip-id="${esc(seg.clip.id)}" title="点击精调转场 (${seg.transDur.toFixed(1)}s)">${esc(trShort)}</button>` : ''}
        </div>
      `;
    }).join('');

    const batchTransOpts = TRANSITION_OPTIONS.map((o) => `
      <option value="${o.value}" ${st.batchTransition === o.value ? 'selected' : ''}>${esc(o.label)}</option>
    `).join('');

    const subTracksHtml = [
      renderSubTrackRowHtml('title', '🏷 主标题轨 (title)', '暂无主标题，可点击上方「+ 添加主标题」', subs, totalDuration),
      renderSubTrackRowHtml('badge', '🔖 场景角标轨 (badge)', '暂无角标，可点击上方「+ 添加角标」', subs, totalDuration),
      renderSubTrackRowHtml('caption', '💬 解说字幕轨 (caption)', '暂无解说字幕，可点击上方「+ 添加字幕」', subs, totalDuration),
    ].join('');

    const queuePills = clips.map((c, idx) => {
      const sel = c.id === st.selectedClipId ? 'selected' : '';
      const dis = c.enabled ? '' : 'disabled';
      return `
        <div class="ed-clip-pill ${sel} ${dis}" data-clip-id="${esc(c.id)}">
          <input type="checkbox" class="ed-clip-toggle" data-clip-id="${esc(c.id)}" ${c.enabled ? 'checked' : ''} title="启用/禁用" />
          <span>${idx + 1}. ${esc(c.title)}</span>
          <button type="button" class="ed-chip-btn ed-clip-move" data-clip-id="${esc(c.id)}" data-dir="-1" title="前移">◀</button>
          <button type="button" class="ed-chip-btn ed-clip-move" data-clip-id="${esc(c.id)}" data-dir="1" title="后移">▶</button>
        </div>
      `;
    }).join('');

    return `
      <div class="ed-timeline-card">
        <div class="ed-tl-header">
          <div class="ed-transport-group">
            <strong style="font-size:13px;">多轨时间轴</strong>
            <button type="button" class="ed-btn sm" id="ed-upload-clip-btn">+ 上传补充视频</button>
            <input type="file" id="ed-upload-clip-input" accept="video/*" class="hidden" />
            <button type="button" class="ed-btn sm" id="ed-add-title-btn">+ 添加主标题</button>
            <button type="button" class="ed-btn sm" id="ed-add-badge-btn">+ 添加角标</button>
            <button type="button" class="ed-btn sm" id="ed-add-cap-btn">+ 添加字幕</button>
          </div>
          <div class="ed-transport-group" style="font-size:11.5px;color:var(--text-muted);">
            <span>时间轴缩放</span>
            <input type="range" id="ed-zoom-range" min="1" max="3" step="0.2" value="${st.zoom}" style="width:90px;" />
          </div>
        </div>

        <div class="ed-tl-viewport">
          <div class="ed-tl-inner" style="width:${Math.round(st.zoom * 100)}%;">
            <div class="ed-playhead" id="ed-playhead" style="left:${phPct.toFixed(3)}%"></div>
            <div class="ed-ruler" id="ed-ruler" title="点击跳转任意时刻">${buildRulerHtml(totalDuration)}</div>

            <div class="ed-track-row">
              <div class="ed-track-label">
                <span>🎞 视频轨 (Clips)</span>
                <span class="ed-batch-trans-bar">
                  <span>✨ 批量转场：</span>
                  <select id="ed-batch-trans" class="ed-select" style="width:auto;padding:2px 6px;font-size:11px;">${batchTransOpts}</select>
                  <input type="number" id="ed-batch-trans-dur" min="0.2" max="1.5" step="0.1" value="${st.batchTransDur.toFixed(1)}" class="ed-input" style="width:52px;padding:2px 4px;font-size:11px;" title="转场时长(秒)" />
                  <button type="button" class="ed-chip-btn active" id="ed-batch-trans-apply">套用全部片段</button>
                </span>
              </div>
              <div class="ed-track-lane" id="ed-clip-lane">${clipBlocks || '<div style="padding:11px;font-size:11.5px;color:#64748b;">暂无启用视频片段</div>'}</div>
            </div>

            ${subTracksHtml}

            <div class="ed-track-row">
              <div class="ed-track-label"><span>🎙 旁白 / 配音轨 (Voiceover)</span><span>旁白发声期间 BGM 将自动避让至 55%</span></div>
              <div class="ed-track-lane vo-lane" id="ed-vo-lane">${voBlockHtml}</div>
            </div>
          </div>
        </div>

        <div class="ed-clip-queue" id="ed-clip-queue">
          ${queuePills || '<span style="font-size:11.5px;color:#64748b;">片段队列为空</span>'}
        </div>

        <div class="ed-bgm-bar">
          <div class="ed-transport-group" style="flex-wrap:wrap;">
            <span>🎵 <strong>背景音乐 (BGM)</strong>：</span>
            ${bgm && bgm.url ? `
              <span class="ed-source-badge ${bgm.auto_generated ? '' : 'manual'}">${bgm.auto_generated ? '✨ 自动合成' : '📁 本地上传'}</span>
              <span>${esc(bgm.filename || '已加载音频')}${bgm.style && BGM_STYLES[bgm.style] ? ' · ' + esc(BGM_STYLES[bgm.style]) : ''}</span>
            ` : '<span style="color:#94a3b8;">未配置背景音乐</span>'}
            <select id="ed-bgm-style" class="ed-select" style="width:auto;padding:3px 6px;font-size:11.5px;">${bgmStyleOpts}</select>
            <button type="button" class="ed-btn sm" id="ed-auto-bgm-btn">✨ 一键自动配乐</button>
            <button type="button" class="ed-btn sm" id="ed-upload-bgm-btn">${bgm && bgm.url ? '更换音乐' : '+ 上传音乐'}</button>
            <input type="file" id="ed-upload-bgm-input" accept="audio/*" class="hidden" />
            ${bgm && bgm.url ? '<button type="button" class="ed-btn sm danger" id="ed-remove-bgm-btn">移除</button>' : ''}
          </div>
          ${bgm && bgm.url ? `
            <div class="ed-transport-group">
              <label style="font-size:11.5px;">音量 <span id="ed-bgm-vol-val">${Math.round((bgm.volume ?? 0.35) * 100)}%</span></label>
              <input type="range" id="ed-bgm-vol" min="0" max="2" step="0.05" value="${bgm.volume ?? 0.35}" style="width:84px;" />
              <label style="font-size:11.5px;display:inline-flex;align-items:center;gap:4px;cursor:pointer;">
                <input type="checkbox" id="ed-bgm-fade" ${bgm.fade_out !== false ? 'checked' : ''} /> 结尾淡出
              </label>
            </div>
          ` : ''}
        </div>

        <div class="ed-vo-bar">
          <div class="ed-transport-group" style="flex-wrap:wrap;">
            <span>🎙 <strong>旁白配音</strong>：</span>
            <span>${vo && vo.url ? esc(vo.filename || '已加载旁白') : '<span style="color:#94a3b8;">未配置旁白</span>'}</span>
            <button type="button" class="ed-btn sm" id="ed-upload-vo-btn">📤 上传旁白音频</button>
            <input type="file" id="ed-upload-vo-input" accept="audio/*,.mp3,.wav,.m4a,.aac,.ogg,.webm" class="hidden" />
            <button type="button" class="ed-btn sm ${st.rec.active ? 'recording' : ''}" id="ed-record-vo-btn">
              ${st.rec.active ? `⏹ 停止并上传 (${st.rec.elapsed.toFixed(1)}s)` : '🎙 录制旁白'}
            </button>
            ${vo && vo.url ? '<button type="button" class="ed-btn sm danger" id="ed-remove-vo-btn">移除</button>' : ''}
          </div>
          ${vo && vo.url ? `
            <div class="ed-transport-group" style="flex-wrap:wrap;">
              <label style="font-size:11.5px;display:inline-flex;align-items:center;gap:4px;cursor:pointer;">
                <input type="checkbox" id="ed-vo-enabled" ${vo.enabled !== false ? 'checked' : ''} /> 启用
              </label>
              <label style="font-size:11.5px;">延迟(s)
                <input type="number" id="ed-vo-delay" step="0.1" min="0" max="600" class="ed-input" style="width:62px;padding:2px 5px;display:inline-block;" value="${Number(vo.delay_sec || 0).toFixed(1)}" />
              </label>
              <label style="font-size:11.5px;">音量 <span id="ed-vo-vol-val">${Math.round((vo.volume ?? 1) * 100)}%</span></label>
              <input type="range" id="ed-vo-vol" min="0" max="2" step="0.05" value="${vo.volume ?? 1}" style="width:84px;" />
            </div>
          ` : ''}
        </div>
      </div>
    `;
  }
  function renderClipInspectorHtml() {
    const clip = st.editor.clips.find((c) => c.id === st.selectedClipId);
    if (!clip) {
      return '<div class="ed-empty-hint">请在时间轴或片段队列中点击选择一个视频片段进行精调</div>';
    }
    const m = clipEffMetrics(clip);
    const enabledList = st.editor.clips.filter((c) => c.enabled && c.video_url);
    const isLastEnabled = enabledList.length > 0 && enabledList[enabledList.length - 1].id === clip.id;
    const transOpts = TRANSITION_OPTIONS.map((o) => `
      <option value="${o.value}" ${clip.transition === o.value ? 'selected' : ''}>${esc(o.label)}</option>
    `).join('');
    return `
      <div class="ed-field">
        <label>片段标题</label>
        <input class="ed-input" data-clip-prop="title" value="${esc(clip.title)}" />
      </div>
      <div class="ed-switch-row">
        <span>在成片中启用此片段</span>
        <input type="checkbox" data-clip-prop="enabled" ${clip.enabled ? 'checked' : ''} />
      </div>
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>入点 (秒) <button type="button" class="ed-chip-btn" id="ed-clip-set-in">设为当前</button></label>
          <input type="number" step="0.1" min="0" max="${m.rawDur.toFixed(2)}" class="ed-input" data-clip-prop="trim_start" value="${Number(clip.trim_start).toFixed(2)}" />
        </div>
        <div class="ed-field">
          <label>出点 (秒) <button type="button" class="ed-chip-btn" id="ed-clip-set-out">设为当前</button></label>
          <input type="number" step="0.1" min="0.1" max="${m.rawDur.toFixed(2)}" class="ed-input" data-clip-prop="trim_end" value="${Number(clip.trim_end).toFixed(2)}" />
        </div>
      </div>
      <div style="font-size:11.5px;color:var(--text-muted);">
        原始时长：${m.rawDur.toFixed(2)}s · 有效时长：<strong id="ed-clip-eff-dur">${m.effDur.toFixed(2)}s</strong>
      </div>
      <div class="ed-field">
        <label>播放倍速 <span id="ed-clip-speed-val">${clip.speed.toFixed(2)}x</span></label>
        <input type="range" min="0.5" max="2.0" step="0.05" data-clip-prop="speed" value="${clip.speed}" />
        <div class="ed-chip-group">
          ${[0.5, 0.75, 1.0, 1.25, 1.5, 2.0].map((sp) => `
            <button type="button" class="ed-chip-btn ed-speed-btn ${Math.abs(clip.speed - sp) < 0.01 ? 'active' : ''}" data-speed="${sp}">${sp}x</button>
          `).join('')}
        </div>
      </div>
      <div class="ed-field">
        <label>片段音量 <span id="ed-clip-vol-val">${Math.round(clip.volume * 100)}%</span></label>
        <input type="range" min="0" max="2.0" step="0.05" data-clip-prop="volume" value="${clip.volume}" />
      </div>
      <div class="ed-field">
        <label>片尾转场（至下一段）</label>
        <select class="ed-select" data-clip-prop="transition" ${isLastEnabled ? 'disabled' : ''}>${transOpts}</select>
        ${isLastEnabled ? '<div style="font-size:11px;color:#fbbf24;">💡 当前为末段视频，末段片尾无需转场</div>' : ''}
      </div>
      <div class="ed-field">
        <label>转场时长 <span id="ed-clip-tdur-val">${Number(clip.transition_duration).toFixed(1)}s</span></label>
        <input type="range" min="0.2" max="1.5" step="0.1" data-clip-prop="transition_duration" value="${clamp(clip.transition_duration, 0.2, 1.5)}" ${isLastEnabled ? 'disabled' : ''} />
      </div>
      <button type="button" class="ed-btn sm" id="ed-clip-apply-all-trans">✨ 将此转场一键应用到全部片段</button>
      <div class="ed-grid-3" style="padding-top:4px;">
        <button type="button" class="ed-btn sm" id="ed-clip-prev-btn">◀ 前移</button>
        <button type="button" class="ed-btn sm" id="ed-clip-next-btn">后移 ▶</button>
        <button type="button" class="ed-btn sm danger" id="ed-clip-del-btn">🗑 删除片段</button>
      </div>
    `;
  }

  function renderSubInspectorHtml() {
    const sub = st.editor.subtitles.find((s) => s.id === st.selectedSubId);
    if (!sub) {
      return `
        <div class="ed-empty-hint">
          请在时间轴或画面上点击选中一条字幕，或使用上方「+ 添加主标题 / 角标 / 字幕」创建新条目。
        </div>
      `;
    }
    const presetsHtml = Object.entries(SUB_PRESETS).map(([k, p]) => `
      <button type="button" class="ed-btn sm ed-preset-btn" data-preset="${k}">✨ ${esc(p.label)}</button>
    `).join('');

    return `
      <div class="ed-field">
        <label>预设样式模板（点击一键套用）</label>
        <div class="ed-preset-grid">${presetsHtml}</div>
      </div>
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>条目类型</label>
          <select class="ed-select" data-sub-prop="kind">
            <option value="title" ${sub.kind === 'title' ? 'selected' : ''}>主标题 (title)</option>
            <option value="badge" ${sub.kind === 'badge' ? 'selected' : ''}>角标 (badge)</option>
            <option value="caption" ${sub.kind === 'caption' ? 'selected' : ''}>解说字幕 (caption)</option>
          </select>
        </div>
        <div class="ed-field">
          <label>对齐方式</label>
          <select class="ed-select" data-sub-prop="align">
            <option value="left" ${sub.align === 'left' ? 'selected' : ''}>左对齐</option>
            <option value="center" ${sub.align === 'center' ? 'selected' : ''}>居中</option>
            <option value="right" ${sub.align === 'right' ? 'selected' : ''}>右对齐</option>
          </select>
        </div>
      </div>
      <div class="ed-field">
        <label>字幕文本内容</label>
        <textarea class="ed-textarea" data-sub-prop="text">${esc(sub.text)}</textarea>
      </div>
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>出现时间 (s) <button type="button" class="ed-chip-btn" id="ed-sub-set-in">设为当前</button></label>
          <input type="number" step="0.1" min="0" class="ed-input" data-sub-prop="start" value="${Number(sub.start).toFixed(2)}" />
        </div>
        <div class="ed-field">
          <label>消失时间 (s) <button type="button" class="ed-chip-btn" id="ed-sub-set-out">设为当前</button></label>
          <input type="number" step="0.1" min="0.1" class="ed-input" data-sub-prop="end" value="${Number(sub.end).toFixed(2)}" />
        </div>
      </div>
    `;
  }
  function renderSubStyleRestHtml(sub) {
    if (!sub) return '';
    return `
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>字体</label>
          <select class="ed-select" data-sub-prop="font_family">
            <option value="Noto Sans CJK SC" ${sub.font_family === 'Noto Sans CJK SC' ? 'selected' : ''}>思源黑体 (Sans)</option>
            <option value="Noto Serif CJK SC" ${sub.font_family === 'Noto Serif CJK SC' ? 'selected' : ''}>思源宋体 (Serif)</option>
          </select>
        </div>
        <div class="ed-field">
          <label>字号 <span id="ed-sub-fs-val">${sub.font_size}px</span></label>
          <input type="range" min="14" max="120" step="1" data-sub-prop="font_size" value="${sub.font_size}" />
        </div>
      </div>
      <div class="ed-grid-2">
        <div class="ed-switch-row"><span>粗体 (Bold)</span><input type="checkbox" data-sub-prop="bold" ${sub.bold ? 'checked' : ''} /></div>
        <div class="ed-switch-row"><span>斜体 (Italic)</span><input type="checkbox" data-sub-prop="italic" ${sub.italic ? 'checked' : ''} /></div>
      </div>
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>文字颜色</label>
          <div class="ed-color-row">
            <input type="color" class="ed-color-input" data-sub-prop="color" value="${esc(sub.color)}" />
            <input type="range" min="0" max="1" step="0.05" data-sub-prop="opacity" value="${sub.opacity}" title="文字不透明度" />
          </div>
        </div>
        <div class="ed-field">
          <label>描边颜色 / 宽 <span id="ed-sub-ow-val">${sub.outline_width}</span></label>
          <div class="ed-color-row">
            <input type="color" class="ed-color-input" data-sub-prop="outline_color" value="${esc(sub.outline_color)}" />
            <input type="range" min="0" max="8" step="0.5" data-sub-prop="outline_width" value="${sub.outline_width}" />
          </div>
        </div>
      </div>
      <div class="ed-field">
        <label>投影强度 <span id="ed-sub-sh-val">${sub.shadow}</span></label>
        <input type="range" min="0" max="6" step="0.5" data-sub-prop="shadow" value="${sub.shadow}" />
      </div>
      <div class="ed-switch-row">
        <span>启用背景底框</span>
        <input type="checkbox" data-sub-prop="bg_enabled" ${sub.bg_enabled ? 'checked' : ''} />
      </div>
      ${sub.bg_enabled ? `
        <div class="ed-grid-2">
          <div class="ed-field">
            <label>底框颜色</label>
            <input type="color" class="ed-color-input" data-sub-prop="bg_color" value="${esc(sub.bg_color)}" />
          </div>
          <div class="ed-field">
            <label>底框透明度 <span id="ed-sub-bgo-val">${Math.round(sub.bg_opacity * 100)}%</span></label>
            <input type="range" min="0" max="1" step="0.05" data-sub-prop="bg_opacity" value="${sub.bg_opacity}" />
          </div>
        </div>
      ` : ''}
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>水平 X% (画布可拖)</label>
          <input type="number" step="0.5" min="0" max="100" class="ed-input" id="ed-input-pos-x" data-sub-prop="pos_x" value="${Number(sub.pos_x).toFixed(1)}" />
        </div>
        <div class="ed-field">
          <label>垂直 Y% (画布可拖)</label>
          <input type="number" step="0.5" min="0" max="100" class="ed-input" id="ed-input-pos-y" data-sub-prop="pos_y" value="${Number(sub.pos_y).toFixed(1)}" />
        </div>
      </div>
      <div class="ed-grid-2">
        <div class="ed-field">
          <label>淡入 (ms)</label>
          <input type="number" step="50" min="0" max="3000" class="ed-input" data-sub-prop="fade_in_ms" value="${sub.fade_in_ms}" />
        </div>
        <div class="ed-field">
          <label>淡出 (ms)</label>
          <input type="number" step="50" min="0" max="3000" class="ed-input" data-sub-prop="fade_out_ms" value="${sub.fade_out_ms}" />
        </div>
      </div>
      <div class="ed-grid-2" style="padding-top:4px;">
        <button type="button" class="ed-btn sm" id="ed-sub-dup-btn">📄 复制此字幕</button>
        <button type="button" class="ed-btn sm danger" id="ed-sub-del-btn">🗑 删除此字幕</button>
      </div>
    `;
  }

  function renderExportInspectorHtml() {
    const { videoDuration } = computeTimeline();
    const enabled = (st.editor.clips || []).filter((c) => c.enabled && c.video_url).length;
    const exportsList = (st.editor.exports || []).slice().reverse();
    let progHtml = '';
    if (st.exportTask) {
      const t = st.exportTask;
      if (t.status !== 'failed' && typeof S().renderTaskProgressLines === 'function') {
        progHtml = `
          <div class="ed-export-progress">
            ${S().renderTaskProgressLines(t)}
            <div class="ed-progress-bar">
              <div class="ed-progress-fill" style="width:${clamp(t.progress || 0, 0, 100)}%"></div>
            </div>
          </div>
        `;
      } else {
        const etaParts = [];
        if (Number(t.stage_eta_seconds) > 0) etaParts.push(`本阶段还需 ${fmtEtaCN(t.stage_eta_seconds)}`);
        if (Number(t.eta_seconds) > 0) etaParts.push(`预计总剩 ${fmtEtaCN(t.eta_seconds)}`);
        if (Number(t.estimated_total_seconds) > 0) etaParts.push(`总计约 ${fmtEtaCN(t.estimated_total_seconds)}`);
        progHtml = `
          <div class="ed-export-progress">
            <div style="display:flex;justify-content:space-between;font-size:12px;">
              <strong>${t.status === 'failed' ? '❌ 导出异常' : '⏳ 正在合成高清成片'}</strong>
              <span>${Math.round(t.progress || 0)}%</span>
            </div>
            <div class="ed-progress-bar">
              <div class="ed-progress-fill" style="width:${clamp(t.progress || 0, 0, 100)}%"></div>
            </div>
            <div style="font-size:11.5px;color:var(--text-muted);">${esc(t.detail || '')}${etaParts.length ? ' · ' + etaParts.join(' · ') : ''}</div>
          </div>
        `;
      }
    }

    const itemsHtml = exportsList.length ? exportsList.map((ex) => `
      <div class="ed-export-item">
        <div style="display:flex;justify-content:space-between;align-items:center;gap:6px;">
          <strong style="font-size:12.5px;word-break:break-all;">${esc(ex.filename || 'export.mp4')}</strong>
          <span style="font-size:11px;color:var(--text-muted);">${fmtSec(ex.duration)} · ${fmtBytes(ex.size_bytes)}</span>
        </div>
        <video class="ed-export-video" controls preload="metadata" src="${esc(mediaUrl(ex.url))}"></video>
        <div class="ed-grid-3">
          <a class="ed-btn sm primary" href="${esc(mediaUrl(ex.url))}" download="${esc(ex.filename || 'export.mp4')}">⬇ MP4</a>
          ${ex.srt_url ? `<a class="ed-btn sm" href="${esc(mediaUrl(ex.srt_url))}" download>⬇ SRT</a>` : '<span></span>'}
          ${ex.ass_url ? `<a class="ed-btn sm" href="${esc(mediaUrl(ex.ass_url))}" download>⬇ ASS</a>` : '<span></span>'}
        </div>
      </div>
    `).join('') : '<div class="ed-empty-hint">暂无导出成片，点击下方按钮一键合成 MP4 与双语/样式字幕文件</div>';

    return `
      <div style="font-size:12px;color:var(--text-muted);line-height:1.5;">
        输出规格：${st.editor.width || 1280}×${st.editor.height || 720} · ${st.editor.fps || 24}fps · 启用片段 ${enabled} 段 · 预估总长 ${fmtSec(videoDuration)}
      </div>
      <button type="button" class="ed-btn primary" id="ed-insp-export-btn" ${st.exportTask && st.exportTask.status !== 'failed' ? 'disabled' : ''}>
        🚀 导出合成高清成片 (MP4 + SRT + ASS)
      </button>
      ${progHtml}
      <div style="font-size:12.5px;font-weight:600;margin-top:4px;">导出成品列表 (${exportsList.length})</div>
      ${itemsHtml}
    `;
  }
  function renderInspectorHtml() {
    const sub = st.editor.subtitles.find((s) => s.id === st.selectedSubId);
    const body = st.inspTab === 'clip'
      ? renderClipInspectorHtml()
      : (st.inspTab === 'sub' ? (renderSubInspectorHtml() + renderSubStyleRestHtml(sub)) : renderExportInspectorHtml());

    return `
      <aside class="ed-inspector" id="ed-inspector">
        <div class="ed-insp-tabs">
          <button type="button" class="ed-insp-tab ${st.inspTab === 'clip' ? 'active' : ''}" data-tab="clip">🎞 片段属性</button>
          <button type="button" class="ed-insp-tab ${st.inspTab === 'sub' ? 'active' : ''}" data-tab="sub">💬 字幕精调</button>
          <button type="button" class="ed-insp-tab ${st.inspTab === 'export' ? 'active' : ''}" data-tab="export">📦 导出成品</button>
        </div>
        <div class="ed-insp-body" id="ed-insp-body">${body}</div>
      </aside>
    `;
  }

  function updateSummaryChip() {
    const el = document.getElementById('ed-summary-chip');
    if (!el || !st.editor) return;
    const { videoDuration } = computeTimeline();
    const clips = st.editor.clips || [];
    const enabledCount = clips.filter((c) => c.enabled && c.video_url).length;
    const subsCount = (st.editor.subtitles || []).length;
    el.textContent = `有效片段 ${enabledCount}/${clips.length} · 字幕 ${subsCount} 条 · 成片 ${fmtSec(videoDuration)}`;
  }

  function renderTimelineOnly() {
    const wrap = document.getElementById('ed-tl-wrap');
    if (wrap) wrap.innerHTML = renderTimelineHtml();
    updateSummaryChip();
  }

  function renderInspectorOnly() {
    const wrap = document.getElementById('ed-insp-wrap');
    if (wrap) wrap.innerHTML = renderInspectorHtml();
  }

  function handleClipPropChange(prop, rawVal, isChecked, shouldRedrawInsp) {
    const clip = st.editor.clips.find((c) => c.id === st.selectedClipId);
    if (!clip) return;
    if (prop === 'enabled') clip.enabled = isChecked;
    else if (prop === 'title' || prop === 'transition') clip[prop] = String(rawVal);
    else clip[prop] = Number(rawVal);

    if (prop === 'trim_start') clip.trim_start = clamp(clip.trim_start, 0, Math.max(0, clip.duration - 0.1));
    if (prop === 'trim_end') clip.trim_end = clamp(clip.trim_end, clip.trim_start + 0.1, clip.duration);
    if (prop === 'speed') clip.speed = clamp(clip.speed, 0.5, 2.0);
    if (prop === 'volume') clip.volume = clamp(clip.volume, 0, 2.0);
    if (prop === 'transition_duration') clip.transition_duration = clamp(clip.transition_duration, 0.2, 1.5);

    markDirty(true);
    const m = clipEffMetrics(clip);
    const effEl = document.getElementById('ed-clip-eff-dur');
    if (effEl) effEl.textContent = m.effDur.toFixed(2) + 's';
    const spEl = document.getElementById('ed-clip-speed-val');
    if (spEl) spEl.textContent = clip.speed.toFixed(2) + 'x';
    const volEl = document.getElementById('ed-clip-vol-val');
    if (volEl) volEl.textContent = Math.round(clip.volume * 100) + '%';
    const tdEl = document.getElementById('ed-clip-tdur-val');
    if (tdEl) tdEl.textContent = Number(clip.transition_duration).toFixed(1) + 's';

    renderTimelineOnly();
    syncMediaToPlayhead(false);
    if (shouldRedrawInsp) renderInspectorOnly();
  }

  function handleSubPropChange(prop, rawVal, isChecked, shouldRedrawInsp) {
    const sub = st.editor.subtitles.find((s) => s.id === st.selectedSubId);
    if (!sub) return;
    if (prop === 'bold' || prop === 'italic' || prop === 'bg_enabled') sub[prop] = isChecked;
    else if (['kind', 'align', 'text', 'font_family', 'color', 'outline_color', 'bg_color'].includes(prop)) {
      sub[prop] = String(rawVal);
    } else {
      sub[prop] = Number(rawVal);
    }

    if (prop === 'font_size') sub.font_size = Math.round(clamp(sub.font_size, 12, 140));
    if (prop === 'start') sub.start = Math.max(0, sub.start);
    if (prop === 'end') sub.end = Math.max(sub.start + 0.1, sub.end);
    if (prop === 'pos_x') sub.pos_x = clamp(sub.pos_x, 0, 100);
    if (prop === 'pos_y') sub.pos_y = clamp(sub.pos_y, 0, 100);
    if (prop === 'bg_enabled') shouldRedrawInsp = true;

    markDirty(true);
    const fsEl = document.getElementById('ed-sub-fs-val');
    if (fsEl) fsEl.textContent = sub.font_size + 'px';
    const owEl = document.getElementById('ed-sub-ow-val');
    if (owEl) owEl.textContent = String(sub.outline_width);
    const shEl = document.getElementById('ed-sub-sh-val');
    if (shEl) shEl.textContent = String(sub.shadow);
    const bgoEl = document.getElementById('ed-sub-bgo-val');
    if (bgoEl) bgoEl.textContent = Math.round(sub.bg_opacity * 100) + '%';

    renderTimelineOnly();
    renderOverlaySubtitles();
    if (shouldRedrawInsp) renderInspectorOnly();
  }
  function seekFromPointerEvent(e, targetEl) {
    const rect = targetEl.getBoundingClientRect();
    if (!rect.width) return;
    const ratio = clamp((e.clientX - rect.left) / rect.width, 0, 1);
    const { totalDuration } = computeTimeline();
    seekTo(ratio * totalDuration);
  }

  function handleRootClick(e) {
    const t = e.target;
    if (t.closest('#ed-sync-btn')) return syncFromDesigns();
    if (t.closest('#ed-save-btn')) return saveEditor(false).catch((err) => toast('保存失败：' + err.message, 'err'));
    if (t.closest('#ed-export-btn') || t.closest('#ed-insp-export-btn')) return startExport();
    if (t.closest('#ed-play-btn')) return st.isPlaying ? stopPlayback() : startPlayback();
    if (t.closest('#ed-head-btn')) return seekTo(0);
    if (t.closest('#ed-mute-btn')) {
      st.muted = !st.muted;
      const btn = document.getElementById('ed-mute-btn');
      if (btn) btn.textContent = st.muted ? '🔇 已静音' : '🔊 声音';
      return syncMediaToPlayhead(false);
    }
    if (t.closest('#ed-prev-clip-btn') || t.closest('#ed-next-clip-btn')) {
      const { segments } = computeTimeline();
      if (!segments.length) return;
      const cur = findActiveSegment(segments, st.playhead);
      const dir = t.closest('#ed-prev-clip-btn') ? -1 : 1;
      const nextIdx = clamp((cur ? cur.index : 0) + dir, 0, segments.length - 1);
      return seekTo(segments[nextIdx].tlStart + 0.01);
    }

    if (t.closest('#ed-upload-clip-btn')) return document.getElementById('ed-upload-clip-input')?.click();
    if (t.closest('#ed-auto-bgm-btn')) return generateAutoBgm();
    if (t.closest('#ed-upload-bgm-btn')) return document.getElementById('ed-upload-bgm-input')?.click();
    if (t.closest('#ed-remove-bgm-btn')) {
      st.editor.bgm = null;
      markDirty(true);
      renderTimelineOnly();
      return syncMediaToPlayhead(false);
    }
    if (t.closest('#ed-upload-vo-btn')) return document.getElementById('ed-upload-vo-input')?.click();
    if (t.closest('#ed-record-vo-btn')) return toggleRecordVoiceover();
    if (t.closest('#ed-remove-vo-btn')) {
      st.editor.voiceover = null;
      markDirty(true);
      renderTimelineOnly();
      return syncMediaToPlayhead(false);
    }

    if (t.closest('#ed-add-title-btn')) return addSubtitle('title');
    if (t.closest('#ed-add-badge-btn')) return addSubtitle('badge');
    if (t.closest('#ed-add-cap-btn')) return addSubtitle('caption');

    const tabBtn = t.closest('.ed-insp-tab');
    if (tabBtn) {
      st.inspTab = tabBtn.dataset.tab;
      return renderInspectorOnly();
    }

    if (t.closest('#ed-batch-trans-apply')) {
      const kind = document.getElementById('ed-batch-trans')?.value || st.batchTransition;
      const dur = document.getElementById('ed-batch-trans-dur')?.value || st.batchTransDur;
      return applyBatchTransition(kind, dur);
    }
    if (t.closest('#ed-clip-apply-all-trans')) {
      const clip = st.editor.clips.find((c) => c.id === st.selectedClipId);
      if (clip) return applyBatchTransition(clip.transition || 'crossfade', clip.transition_duration || 0.6);
      return;
    }

    const transPill = t.closest('[data-trans-clip-id]');
    if (transPill) {
      e.stopPropagation();
      st.selectedClipId = transPill.dataset.transClipId;
      st.inspTab = 'clip';
      renderTimelineOnly();
      renderInspectorOnly();
      document.querySelector('#ed-inspector select[data-clip-prop="transition"]')?.focus();
      return;
    }

    const moveBtn = t.closest('.ed-clip-move');
    if (moveBtn) {
      e.stopPropagation();
      return moveClip(moveBtn.dataset.clipId, Number(moveBtn.dataset.dir));
    }

    const clipEl = t.closest('[data-clip-id]');
    if (clipEl && !t.classList.contains('ed-clip-toggle')) {
      st.selectedClipId = clipEl.dataset.clipId;
      st.inspTab = 'clip';
      renderTimelineOnly();
      return renderInspectorOnly();
    }

    const subEl = t.closest('[data-sub-id]');
    if (subEl) {
      st.selectedSubId = subEl.dataset.subId;
      st.inspTab = 'sub';
      renderTimelineOnly();
      renderInspectorOnly();
      return renderOverlaySubtitles();
    }

    if (t.closest('#ed-clip-set-in')) {
      const clip = st.editor.clips.find((c) => c.id === st.selectedClipId);
      const seg = computeTimeline().segments.find((s) => s.clip.id === st.selectedClipId);
      if (clip && seg) {
        const localT = clamp(seg.tStart + (st.playhead - seg.tlStart) * seg.speed, 0, clip.trim_end - 0.1);
        handleClipPropChange('trim_start', localT, false, true);
      }
      return;
    }
    if (t.closest('#ed-clip-set-out')) {
      const clip = st.editor.clips.find((c) => c.id === st.selectedClipId);
      const seg = computeTimeline().segments.find((s) => s.clip.id === st.selectedClipId);
      if (clip && seg) {
        const localT = clamp(seg.tStart + (st.playhead - seg.tlStart) * seg.speed, clip.trim_start + 0.1, clip.duration);
        handleClipPropChange('trim_end', localT, false, true);
      }
      return;
    }
    if (t.closest('#ed-clip-prev-btn')) return moveClip(st.selectedClipId, -1);
    if (t.closest('#ed-clip-next-btn')) return moveClip(st.selectedClipId, 1);
    if (t.closest('#ed-clip-del-btn')) return deleteClip(st.selectedClipId);

    const spBtn = t.closest('.ed-speed-btn');
    if (spBtn) return handleClipPropChange('speed', spBtn.dataset.speed, false, true);

    const presetBtn = t.closest('.ed-preset-btn');
    if (presetBtn) return applyPreset(presetBtn.dataset.preset);

    if (t.closest('#ed-sub-set-in')) return handleSubPropChange('start', st.playhead.toFixed(2), false, true);
    if (t.closest('#ed-sub-set-out')) return handleSubPropChange('end', Math.max(st.playhead, 0.2).toFixed(2), false, true);
    if (t.closest('#ed-sub-dup-btn')) return duplicateSub(st.selectedSubId);
    if (t.closest('#ed-sub-del-btn')) return deleteSub(st.selectedSubId);

    if (t.closest('#ed-ruler') || t.id === 'ed-clip-lane' || t.dataset.subLane === '1' || t.id === 'ed-vo-lane') {
      seekFromPointerEvent(e, t.closest('.ed-tl-inner') || t);
    }
  }
  function handleRootInput(e) {
    const t = e.target;
    if (t.id === 'ed-batch-trans-dur') {
      st.batchTransDur = clamp(t.value, 0.2, 1.5);
      return;
    }
    if (t.id === 'ed-zoom-range') {
      st.zoom = clamp(t.value, 1, 3);
      const inner = document.querySelector('#step-4 .ed-tl-inner');
      if (inner) inner.style.width = Math.round(st.zoom * 100) + '%';
      return;
    }
    if (t.id === 'ed-bgm-vol' && st.editor.bgm) {
      st.editor.bgm.volume = clamp(t.value, 0, 2);
      const lbl = document.getElementById('ed-bgm-vol-val');
      if (lbl) lbl.textContent = Math.round(st.editor.bgm.volume * 100) + '%';
      markDirty(true);
      return syncMediaToPlayhead(false);
    }
    if (t.id === 'ed-vo-vol' && st.editor.voiceover) {
      st.editor.voiceover.volume = clamp(t.value, 0, 2);
      const lbl = document.getElementById('ed-vo-vol-val');
      if (lbl) lbl.textContent = Math.round(st.editor.voiceover.volume * 100) + '%';
      markDirty(true);
      return syncMediaToPlayhead(false);
    }
    if (t.id === 'ed-vo-delay' && st.editor.voiceover) {
      st.editor.voiceover.delay_sec = Math.max(0, Number(t.value) || 0);
      markDirty(true);
      const voBlk = document.querySelector('#ed-vo-lane .ed-vo-block');
      if (voBlk) {
        const { totalDuration } = computeTimeline();
        voBlk.style.left = clamp((st.editor.voiceover.delay_sec / totalDuration) * 100, 0, 95).toFixed(2) + '%';
      }
      return syncMediaToPlayhead(false);
    }
    if (t.dataset.clipProp && t.type !== 'checkbox') {
      return handleClipPropChange(t.dataset.clipProp, t.value, false, false);
    }
    if (t.dataset.subProp && t.type !== 'checkbox') {
      return handleSubPropChange(t.dataset.subProp, t.value, false, false);
    }
  }

  function handleRootChange(e) {
    const t = e.target;
    if (t.id === 'ed-batch-trans') {
      st.batchTransition = TRANSITION_MAP[t.value] ? t.value : 'crossfade';
      return;
    }
    if (t.id === 'ed-batch-trans-dur') {
      st.batchTransDur = clamp(t.value, 0.2, 1.5);
      return;
    }
    if (t.id === 'ed-bgm-style') {
      st.bgmStyle = t.value || 'auto';
      return;
    }
    if (t.id === 'ed-guides-chk') {
      st.showGuides = t.checked;
      document.getElementById('ed-safe-guides')?.classList.toggle('hidden', !st.showGuides);
      return;
    }
    if (t.id === 'ed-upload-clip-input' && t.files && t.files[0]) {
      const f = t.files[0];
      t.value = '';
      return uploadClipFile(f);
    }
    if (t.id === 'ed-upload-bgm-input' && t.files && t.files[0]) {
      const f = t.files[0];
      t.value = '';
      return uploadBgmFile(f);
    }
    if (t.id === 'ed-upload-vo-input' && t.files && t.files[0]) {
      const f = t.files[0];
      t.value = '';
      return uploadVoiceoverFile(f);
    }
    if (t.id === 'ed-bgm-fade' && st.editor.bgm) {
      st.editor.bgm.fade_out = t.checked;
      markDirty(true);
      return syncMediaToPlayhead(false);
    }
    if (t.id === 'ed-vo-enabled' && st.editor.voiceover) {
      st.editor.voiceover.enabled = t.checked;
      markDirty(true);
      renderTimelineOnly();
      return syncMediaToPlayhead(false);
    }
    if (t.classList.contains('ed-clip-toggle')) {
      const c = st.editor.clips.find((x) => x.id === t.dataset.clipId);
      if (c) {
        c.enabled = t.checked;
        markDirty(true);
        renderTimelineOnly();
        syncMediaToPlayhead(true);
      }
      return;
    }
    if (t.dataset.clipProp && (t.type === 'checkbox' || t.tagName === 'SELECT')) {
      return handleClipPropChange(t.dataset.clipProp, t.value, t.checked, true);
    }
    if (t.dataset.subProp && (t.type === 'checkbox' || t.tagName === 'SELECT')) {
      return handleSubPropChange(t.dataset.subProp, t.value, t.checked, true);
    }
  }

  function bindPointerInteractions(root) {
    if (root.dataset.edBound === '1') return;
    root.dataset.edBound = '1';
    root.addEventListener('click', handleRootClick);
    root.addEventListener('input', handleRootInput);
    root.addEventListener('change', handleRootChange);

    let scrubbingRuler = false;
    root.addEventListener('mousedown', (e) => {
      const subNode = e.target.closest('.ed-sub-node');
      if (subNode) {
        const sub = st.editor.subtitles.find((s) => s.id === subNode.dataset.subId);
        if (!sub) return;
        e.preventDefault();
        st.selectedSubId = sub.id;
        st.inspTab = 'sub';
        st.dragSub = { id: sub.id, startX: e.clientX, startY: e.clientY, origX: sub.pos_x, origY: sub.pos_y };
        subNode.classList.add('dragging');
        renderInspectorOnly();
        return;
      }
      if (e.target.closest('#ed-ruler')) {
        scrubbingRuler = true;
        const inner = e.target.closest('.ed-tl-inner');
        if (inner) seekFromPointerEvent(e, inner);
      }
    });

    window.addEventListener('mousemove', (e) => {
      if (scrubbingRuler) {
        const inner = document.querySelector('#step-4 .ed-tl-inner');
        if (inner) seekFromPointerEvent(e, inner);
        return;
      }
      if (!st.dragSub) return;
      const canvas = document.getElementById('ed-canvas-16x9');
      const sub = st.editor && st.editor.subtitles.find((s) => s.id === st.dragSub.id);
      if (!canvas || !sub) return;
      const dxPct = ((e.clientX - st.dragSub.startX) / (canvas.clientWidth || 1)) * 100;
      const dyPct = ((e.clientY - st.dragSub.startY) / (canvas.clientHeight || 1)) * 100;
      sub.pos_x = Number(clamp(st.dragSub.origX + dxPct, 0, 100).toFixed(1));
      sub.pos_y = Number(clamp(st.dragSub.origY + dyPct, 0, 100).toFixed(1));
      const ix = document.getElementById('ed-input-pos-x');
      const iy = document.getElementById('ed-input-pos-y');
      if (ix) ix.value = sub.pos_x.toFixed(1);
      if (iy) iy.value = sub.pos_y.toFixed(1);
      markDirty(true);
      renderOverlaySubtitles();
    });

    window.addEventListener('mouseup', () => {
      scrubbingRuler = false;
      if (st.dragSub) {
        st.dragSub = null;
        renderOverlaySubtitles();
      }
    });
  }

  function render(project) {
    const root = document.getElementById('step-4');
    if (!root) return;
    root.classList.add('ed-root');
    bindPointerInteractions(root);

    st.project = project || S().state?.currentProject || null;
    st.editor = cloneEditorFromProject(st.project);
    st.dirty = false;
    st.currentVideoUrl = '';

    if (!st.selectedClipId || !st.editor.clips.some((c) => c.id === st.selectedClipId)) {
      st.selectedClipId = st.editor.clips[0] ? st.editor.clips[0].id : null;
    }
    if (!st.selectedSubId || !st.editor.subtitles.some((s) => s.id === st.selectedSubId)) {
      st.selectedSubId = st.editor.subtitles[0] ? st.editor.subtitles[0].id : null;
    }

    root.innerHTML = `
      ${renderToolbarHtml()}
      <div class="ed-workspace">
        <div class="ed-main-col">
          ${renderStageHtml()}
          <div id="ed-tl-wrap">${renderTimelineHtml()}</div>
        </div>
        <div id="ed-insp-wrap">${renderInspectorHtml()}</div>
      </div>
    `;

    renderToolbarProgress();
    syncMediaToPlayhead(true);

    const canvas = document.getElementById('ed-canvas-16x9');
    if (canvas && typeof ResizeObserver !== 'undefined') {
      if (st.resizeObs) st.resizeObs.disconnect();
      st.resizeObs = new ResizeObserver(() => renderOverlaySubtitles());
      st.resizeObs.observe(canvas);
    }
  }

  function onEnter(project) {
    st.playhead = 0;
    render(project);
  }

  function onLeave() {
    stopPlayback();
    stopVoiceoverRecorder(false);
    if (st.resizeObs) {
      st.resizeObs.disconnect();
      st.resizeObs = null;
    }
  }

  window.STUDIO = window.STUDIO || {};
  window.STUDIO.editorView = { render, onEnter, onLeave };
})();
