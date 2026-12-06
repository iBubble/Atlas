window.SRVOR = (() => {
  const PAGE_ROUTES = {
    chat: "/chat",
    t2i: "/t2i",
    i2i: "/i2i",
    image: "/image",
    video: "/video",
    recast: "/recast",
    music: "/music",
    gallery: "/gallery",
    api: "/api-docs",
  };
  const state = {
    authenticated: false,
    currentPage: document.body?.dataset?.page || "chat",
    services: {},
    npu5: null,
    defaults: { turbo_fl2v_path: "", turbo_ref2v_path: "" },
    lorasByTarget: { t2i: [], i2i: [], image: [], video: [] },
    lorasLoaded: false,
    lorasUpdatedAt: "",
    statusTimer: null,
    telemetry: null,
    telemetryTimer: null,
    teleFocus: "",
    telePinned: false,
    teleOpen: false,
    statusHoverId: "",
  };
  let lorasInflight = null;
  let teleCloseTimer = null;
  let statusCloseTimer = null;

  function $(sel, root = document) { return root.querySelector(sel); }
  function $$(sel, root = document) { return Array.from(root.querySelectorAll(sel)); }

  function esc(str) {
    return String(str ?? "").replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
  }

  function renderMarkdown(text) {
    const safe = esc(text || "");
    return safe
      .replace(/```([\w-]*)\n([\s\S]*?)```/g, (_, lang, code) => `<pre><code class="lang-${lang}">${code}</code></pre>`)
      .replace(/`([^`\n]+)`/g, "<code>$1</code>")
      .replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>")
      .replace(/^### (.+)$/gm, "<h4>$1</h4>")
      .replace(/^## (.+)$/gm, "<h3>$1</h3>")
      .replace(/\n/g, "<br>");
  }

  function toast(msg, type = "info") {
    const box = $("#toast-container");
    const el = document.createElement("div");
    el.className = `toast ${type}`;
    el.textContent = msg;
    box.appendChild(el);
    setTimeout(() => el.remove(), 4500);
  }

  function formatDuration(ms) {
    const sec = Math.max(0, Math.floor((ms || 0) / 1000));
    const m = Math.floor(sec / 60);
    const s = sec % 60;
    return m > 0 ? `${m}分 ${s}秒` : `${s}秒`;
  }

  function formatSec(sec) {
    const s = Math.max(0, Math.floor(sec || 0));
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    if (h > 0) return `${h}小时${m}分${r}秒`;
    return m > 0 ? `${m}分${r}秒` : `${r}秒`;
  }

  function formatBytes(n) {
    if (!n) return "0 B";
    if (n < 1024) return `${n} B`;
    if (n < 1048576) return `${(n / 1024).toFixed(1)} KB`;
    return `${(n / 1048576).toFixed(2)} MB`;
  }

  async function apiFetch(url, options = {}) {
    const resp = await fetch(url, { credentials: "same-origin", ...options });
    if (resp.status === 401) {
      showLogin();
      throw new Error("登录会话已过期，请重新登录");
    }
    return resp;
  }

  function renderStatusBar() {
    const bar = $("#status-bar");
    if (!bar) return;
    const order = [
      ["llm", "Qwen3.8"],
      ["z_image", "文生图"],
      ["qwen_edit", "图生图"],
      ["image", "4K精绘"],
      ["video", "音视频"],
      ["music", "YuE2-3B"],
    ];
    const labelMap = { online: "", standby: "待命", deploying: "加载", offline: "离线", degraded: "异常" };
    const n5 = state.npu5;
    const bySvc = state.telemetry?.concurrency?.by_service || {};
    bar.innerHTML = order.map(([id, shortName]) => {
      const s = state.services[id] || { name: shortName, port: "-", state: id === "image" ? "standby" : "deploying", online: false };
      let stText = labelMap[s.state] ?? s.state;
      if (id === "qwen_edit" && !s.online && n5 && n5.available && n5.weights_ready && !n5.weights_ready.qwen_edit) {
        stText = "待下载";
      }
      const sq = bySvc[id];
      let qBadge = "";
      if (sq && (sq.running > 0 || sq.queued > 0)) {
        const qText = sq.queued > 0 ? (sq.running > 0 ? `${sq.running}跑/${sq.queued}排` : `${sq.queued}排`) : `${sq.running}跑`;
        qBadge = `<span class="status-q-badge ${sq.queued > 0 ? "is-queue" : ""}">${esc(qText)}</span>`;
      }
      const activeCls = state.statusHoverId === id ? " is-active" : "";
      const pillCls = (s.state === "standby" ? "status-pill is-standby" : "status-pill") + activeCls;
      return `<div class="${pillCls}" data-svc-id="${esc(id)}" tabindex="0">
        <span class="status-led ${esc(s.state)}"></span>
        <strong>${esc(shortName)}</strong>${stText ? `<span>${esc(stText)}</span>` : ""}${qBadge}
      </div>`;
    }).join("");
    if (state.statusHoverId) {
      renderStatusPopover(state.statusHoverId);
    }
  }

  async function refreshStatus() {
    if (!state.authenticated) return null;
    try {
      const resp = await apiFetch("/api/status");
      if (!resp.ok) return null;
      const data = await resp.json();
      state.services = data.services || {};
      if (data.npu5) state.npu5 = data.npu5;
      if (data.defaults) state.defaults = data.defaults;
      renderStatusBar();
      document.dispatchEvent(new CustomEvent("srvor:status", { detail: data }));
      if (data.npu5) document.dispatchEvent(new CustomEvent("srvor:npu5", { detail: data.npu5 }));
      return data;
    } catch (_) { return null; }
  }

  function teleTempTone(t) {
    if (t === null || t === undefined || t <= 0) return "";
    if (t >= 85) return "is-err";
    if (t >= 75) return "is-warn";
    if (t >= 60) return "is-moderate";
    return "is-ok";
  }

  function telePowerTone(w) {
    if (w === null || w === undefined || w <= 0) return "";
    if (w >= 1250) return "is-err";
    if (w >= 950) return "is-warn";
    return "is-ok";
  }

  function telePressureTone(level) {
    return { idle: "is-ok", moderate: "is-moderate", high: "is-warn", critical: "is-err" }[level] || "";
  }

  function renderTelemetry() {
    const badgesEl = $("#telemetry-badges");
    const popEl = $("#telemetry-popover");
    if (!badgesEl || !popEl) return;
    const d = state.telemetry;
    const hw = d?.hardware;
    const conc = d?.concurrency;
    const hwOk = Boolean(hw && hw.available && hw.srvor && hw.srvor.card_count > 0);
    const pwrVal = hwOk ? `${Math.round(hw.srvor.power_w || 0)}W` : "--W";
    const tmpVal = hwOk && hw.srvor.temp_max_c > 0 ? `${Math.round(hw.srvor.temp_max_c)}°C` : "--°C";
    const pwrTone = hwOk ? telePowerTone(hw.srvor.power_w) : "";
    const tmpTone = hwOk ? teleTempTone(hw.srvor.temp_max_c) : "";
    const lvl = conc?.level || "idle";
    const lvlLabel = conc?.label || "检测中";
    const score = d ? `${conc?.score ?? 0}%` : "--";
    const prsTone = d ? telePressureTone(lvl) : "";
    const rCnt = Number(conc?.running || 0);
    const qCnt = Number(conc?.queued || 0);
    const qTone = !d ? "" : (qCnt > 0 ? "is-warn" : (rCnt > 0 ? "is-moderate" : "is-ok"));
    const qBadgeText = !d ? "--" : (qCnt > 0 ? (rCnt > 0 ? `${rCnt}跑/${qCnt}排` : `${qCnt}排队`) : (rCnt > 0 ? `${rCnt}执行` : "空闲"));
    const pwrIcon = `<svg class="tele-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="13 2 3 14 12 14 11 22 21 10 12 10 13 2"/></svg>`;
    const tmpIcon = `<svg class="tele-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M14 14.76V3.5a2.5 2.5 0 0 0-5 0v11.26a4.5 4.5 0 1 0 5 0z"/></svg>`;
    const qIcon = `<svg class="tele-icon" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><line x1="8" y1="6" x2="21" y2="6"/><line x1="8" y1="12" x2="21" y2="12"/><line x1="8" y1="18" x2="21" y2="18"/><circle cx="4" cy="6" r="1"/><circle cx="4" cy="12" r="1"/><circle cx="4" cy="18" r="1"/></svg>`;

    badgesEl.innerHTML = `
      <span class="tele-chip ${pwrTone}" data-tele-focus="power">${pwrIcon}<span class="tele-label">功率</span><strong>${esc(pwrVal)}</strong></span>
      <span class="tele-chip ${tmpTone}" data-tele-focus="temp">${tmpIcon}<span class="tele-label">温度</span><strong>${esc(tmpVal)}</strong></span>
      <span class="tele-chip ${prsTone}" data-tele-focus="concurrency"><span class="tele-dot"></span><span class="tele-label">并发</span><strong>${esc(lvlLabel)} ${esc(score)}</strong></span>
      <span class="tele-chip ${qTone}" data-tele-focus="queue">${qIcon}<span class="tele-label">排队</span><strong>${esc(qBadgeText)}</strong></span>`;
    if (state.teleOpen) {
      popEl.innerHTML = renderTelemetryPopover(d, state.teleFocus);
    }
  }

  async function refreshTelemetry(force = false) {
    if (!state.authenticated) return null;
    try {
      const resp = await apiFetch(force ? "/api/telemetry?force=1" : "/api/telemetry");
      if (!resp.ok) return null;
      const data = await resp.json();
      state.telemetry = data;
      renderTelemetry();
      renderStatusBar();
      document.dispatchEvent(new CustomEvent("srvor:telemetry", { detail: data }));
      return data;
    } catch (_) { return null; }
  }

  function fmtOpt(val, unit, digits = 1) {
    if (val === null || val === undefined || !Number.isFinite(Number(val))) return "--";
    return `${Number(val).toFixed(digits)}${unit}`;
  }

  function renderActiveTasksList(list, emptyMsg, extRun = 0, extQueue = 0) {
    const items = Array.isArray(list) ? list : [];
    const extParts = [];
    if (extRun > 0) extParts.push(`另有 ${esc(String(extRun))} 个实时对话/API 请求执行中`);
    if (extQueue > 0) extParts.push(`${extParts.length ? "" : "另有 "}${esc(String(extQueue))} 个等待调度`);
    const extLine = extParts.length ? `<div class="tele-empty">${extParts.join("，")}</div>` : "";
    if (!items.length && !extLine) {
      return `<div class="tele-empty">${esc(emptyMsg || "当前无正在执行或排队中的生成任务")}</div>`;
    }
    const cards = items.map(t => {
      const isQ = t.status === "queued";
      const badge = isQ ? `排队 #${t.queue_position || 1}` : "执行中";
      const pct = Math.min(100, Math.max(0, Number(t.progress || 0)));
      const times = [];
      if (t.elapsed_seconds > 0) times.push(`已用 ${formatSec(t.elapsed_seconds)}`);
      if (t.eta_seconds > 0) times.push(`约剩 ${formatSec(t.eta_seconds)}`);
      const tag = t.route ? "a" : "div";
      const href = t.route ? ` href="${esc(t.route)}"` : "";
      return `<${tag} class="tele-task-item"${href}>
        <div class="tele-task-head">
          <span class="tele-task-left">
            <span class="tele-task-badge ${isQ ? "is-queued" : "is-running"}">${esc(badge)}</span>
            <span class="tele-task-kind">${esc(t.kind_label || t.kind)}</span>
          </span>
          <span class="tele-task-pct">${esc(String(pct))}%</span>
        </div>
        ${t.prompt ? `<div class="tele-task-prompt" title="${esc(t.prompt)}">${esc(t.prompt)}</div>` : ""}
        <div class="tele-task-meta">
          <span class="tele-task-stage">${esc(t.stage_label || (isQ ? "等待调度" : "处理中"))}</span>
          <span class="tele-task-time">${esc(times.join(" · "))}</span>
        </div>
        <div class="tele-task-bar"><div class="tele-task-bar-fill ${isQ ? "is-queued" : ""}" style="width:${pct}%"></div></div>
      </${tag}>`;
    }).join("");
    return `<div class="tele-task-list">${cards}</div>${extLine}`;
  }

  function renderTelemetryPopover(d, focus) {
    if (!d) return `<div class="tele-pop-head"><span class="tele-pop-title">系统实时遥测详情</span><span class="tele-pop-meta">正在采集…</span></div>`;
    const hw = d.hardware || {};
    const sr = hw.srvor || {};
    const pr = hw.prod_ref || {};
    const ha = hw.host_all || {};
    const conc = d.concurrency || {};
    const hwOk = Boolean(hw.available && sr.card_count > 0);
    const age = Number.isFinite(Number(d.age_seconds)) ? `${Number(d.age_seconds).toFixed(1)}s 前采集` : "实时快照";

    const cardsHtml = hwOk && Array.isArray(hw.cards) && hw.cards.length
      ? hw.cards.map(c => {
          const hbmG = `${(Number(c.hbm_used_mb || 0) / 1024).toFixed(1)}/${(Number(c.hbm_total_mb || 0) / 1024).toFixed(0)}G`;
          const aiVal = c.aicore_pct === null || c.aicore_pct === undefined ? 0 : Number(c.aicore_pct);
          const aiCls = aiVal >= 85 ? "is-err" : (aiVal >= 60 ? "is-warn" : "is-ai");
          const hbmCls = Number(c.hbm_pct || 0) >= 90 ? "is-warn" : "";
          return `<div class="tele-card-row">
            <div class="tele-card-top">
              <span class="tele-card-name">NPU ${esc(c.id)} <span class="tele-card-role">${esc(c.role || "")}</span></span>
              <span class="tele-card-nums"><strong>${esc(fmtOpt(c.power_w, "W"))}</strong> · <strong>${esc(fmtOpt(c.temp_c, "°C", 0))}</strong></span>
            </div>
            <div class="tele-bars">
              <div class="tele-bar-item"><span>核 ${esc(fmtOpt(c.aicore_pct, "%", 0))}</span><div class="tele-bar-track"><div class="tele-bar-fill ${aiCls}" style="width:${Math.min(100, Math.max(0, aiVal))}%"></div></div></div>
              <div class="tele-bar-item"><span>显存 ${esc(hbmG)}</span><div class="tele-bar-track"><div class="tele-bar-fill ${hbmCls}" style="width:${Math.min(100, Math.max(0, Number(c.hbm_pct || 0)))}%"></div></div></div>
            </div>
          </div>`;
        }).join("")
      : `<div class="tele-warn-banner">⚠️ ${esc(hw.error || "宿主机硬件遥测暂不可达，当前仅展示任务队列与并发压力")}</div>`;

    const pipesHtml = (Array.isArray(conc.pipelines) ? conc.pipelines : []).map(p => {
      const cls = p.queued > 0 ? "is-queue" : (p.running > 0 ? "is-busy" : "");
      return `<div class="tele-pipe-row">
        <div class="tele-pipe-left"><strong>${esc(p.label)}</strong><span>${esc(p.hardware)}</span></div>
        <span class="tele-pipe-right ${cls}">${esc(p.detail || "空闲待命")}</span>
      </div>`;
    }).join("");

    const activeTasks = Array.isArray(conc.active_tasks) ? conc.active_tasks : [];
    const taskRunCnt = activeTasks.filter(t => t.status === "running").length;
    const taskQueueCnt = activeTasks.filter(t => t.status === "queued").length;
    const extRun = Math.max(0, Number(conc.running || 0) - taskRunCnt);
    const extQueue = Math.max(0, Number(conc.queued || 0) - taskQueueCnt);
    const tasksHtml = renderActiveTasksList(activeTasks, "当前全部任务通道空闲，暂无排队任务", extRun, extQueue);
    const cpu = hw.cpu || {};
    const mem = hw.memory || {};
    const prodLine = hwOk && pr.card_count > 0
      ? `NPU 0–3 (现网只读参考): ${fmtOpt(pr.power_w, "W")} · 最高 ${fmtOpt(pr.temp_max_c, "°C", 0)} · 核心 ${fmtOpt(pr.aicore_avg_pct, "%", 0)}`
      : "NPU 0–3 现网区保持零触碰隔离";
    const hwFocusCls = focus === "power" || focus === "temp" ? "is-focused" : "";
    return `
      <div class="tele-pop-head">
        <span class="tele-pop-title">系统实时遥测详情 ${state.telePinned ? "· 已固定" : ""}</span>
        <span class="tele-pop-meta">${esc(age)} · 5s 刷新${state.telePinned ? " · 点击外部收起" : ""}</span>
      </div>
      <div class="tele-kpi-grid">
        <div class="tele-kpi-card ${focus === "power" ? "is-focused" : ""}">
          <span class="tele-kpi-label">SRVOR 功率 (4–7)</span>
          <span class="tele-kpi-val">${esc(hwOk ? fmtOpt(sr.power_w, " W") : "-- W")}</span>
          <span class="tele-kpi-sub">整机 ${esc(String(ha.card_count || 0))} 卡 ${esc(hwOk ? fmtOpt(ha.power_w, " W") : "--")}</span>
        </div>
        <div class="tele-kpi-card ${focus === "temp" ? "is-focused" : ""}">
          <span class="tele-kpi-label">SRVOR 最高温度</span>
          <span class="tele-kpi-val">${esc(hwOk && sr.temp_max_c > 0 ? fmtOpt(sr.temp_max_c, "°C", 0) : "--°C")}</span>
          <span class="tele-kpi-sub">均值 ${esc(hwOk && sr.temp_avg_c > 0 ? fmtOpt(sr.temp_avg_c, "°C") : "--")} · 核心 ${esc(hwOk ? fmtOpt(sr.aicore_avg_pct, "%", 0) : "--")}</span>
        </div>
        <div class="tele-kpi-card ${focus === "concurrency" || focus === "queue" ? "is-focused" : ""}">
          <span class="tele-kpi-label">综合并发压力</span>
          <span class="tele-kpi-val">${esc(conc.label || "空闲")} ${esc(String(conc.score ?? 0))}%</span>
          <span class="tele-kpi-sub">执行 ${esc(String(conc.running ?? 0))} · 排队 ${esc(String(conc.queued ?? 0))}</span>
        </div>
      </div>
      <div class="tele-section ${focus === "queue" ? "is-focused" : ""}">
        <div class="tele-sec-head"><span>各任务排队与执行明细</span><span class="tele-sec-sub">运行 ${esc(String(conc.running ?? 0))} · 排队 ${esc(String(conc.queued ?? 0))}</span></div>
        ${tasksHtml}
      </div>
      <div class="tele-section ${hwFocusCls}">
        <div class="tele-sec-head"><span>SRVOR 独立栈 (NPU 4–7)</span><span class="tele-sec-sub">显存总计 ${esc(hwOk ? `${(sr.hbm_used_mb / 1024).toFixed(1)}/${(sr.hbm_total_mb / 1024).toFixed(0)} GB` : "--")}</span></div>
        ${cardsHtml}
      </div>
      <div class="tele-section ${focus === "concurrency" ? "is-focused" : ""}">
        <div class="tele-sec-head"><span>模型通道并发与排队</span><span class="tele-sec-sub">已对引擎与任务队列去重</span></div>
        ${pipesHtml}
      </div>
      <div class="tele-pop-foot">
        <div class="tele-foot-row">
          <span>CPU ${esc(fmtOpt(cpu.used_pct, "%"))} (${esc(String(cpu.cores || "--"))}核 · load ${esc(String(cpu.load1 ?? "--"))})</span>
          <span>内存 ${esc(fmtOpt(mem.used_gb, ""))}/${esc(fmtOpt(mem.total_gb, " GB"))} (${esc(fmtOpt(mem.used_pct, "%"))})</span>
        </div>
        <div>${esc(prodLine)}</div>
      </div>`;
  }

  function openTelemetryPopover(focus = "") {
    if (teleCloseTimer) { clearTimeout(teleCloseTimer); teleCloseTimer = null; }
    if (focus) state.teleFocus = focus;
    state.teleOpen = true;
    const strip = $("#telemetry-strip");
    const pop = $("#telemetry-popover");
    if (strip) strip.classList.add("is-open");
    if (pop) {
      pop.innerHTML = renderTelemetryPopover(state.telemetry, state.teleFocus);
      pop.classList.remove("hidden");
    }
  }

  function closeTelemetryPopover(force = false) {
    if (!force && state.telePinned) return;
    if (teleCloseTimer) { clearTimeout(teleCloseTimer); teleCloseTimer = null; }
    state.teleOpen = false;
    state.telePinned = false;
    state.teleFocus = "";
    $("#telemetry-strip")?.classList.remove("is-open");
    $("#telemetry-popover")?.classList.add("hidden");
  }

  function scheduleCloseTelemetryPopover() {
    if (state.telePinned) return;
    if (teleCloseTimer) clearTimeout(teleCloseTimer);
    teleCloseTimer = setTimeout(() => closeTelemetryPopover(false), 180);
  }

  function initTelemetryHover() {
    const strip = $("#telemetry-strip");
    const badges = $("#telemetry-badges");
    if (!strip || !badges) return;
    renderTelemetry();
    strip.addEventListener("mouseenter", () => openTelemetryPopover());
    strip.addEventListener("mouseleave", scheduleCloseTelemetryPopover);
    badges.addEventListener("mouseover", e => {
      const chip = e.target.closest("[data-tele-focus]");
      if (chip) openTelemetryPopover(chip.dataset.teleFocus);
    });
    badges.addEventListener("focusin", () => openTelemetryPopover());
    strip.addEventListener("focusout", e => {
      if (!strip.contains(e.relatedTarget)) scheduleCloseTelemetryPopover();
    });
    badges.addEventListener("click", e => {
      const chip = e.target.closest("[data-tele-focus]");
      const f = chip ? chip.dataset.teleFocus : state.teleFocus;
      if (state.telePinned && state.teleOpen && (!chip || state.teleFocus === f)) {
        closeTelemetryPopover(true);
      } else {
        state.telePinned = true;
        openTelemetryPopover(f);
      }
    });
    document.addEventListener("click", e => {
      if (state.teleOpen && !strip.contains(e.target)) closeTelemetryPopover(true);
    });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && state.teleOpen) closeTelemetryPopover(true);
    });
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden && state.authenticated) refreshTelemetry();
    });
  }

  function ensureStatusPopover() {
    let pop = $("#status-popover");
    if (pop) return pop;
    pop = document.createElement("div");
    pop.id = "status-popover";
    pop.className = "status-popover hidden";
    pop.setAttribute("role", "tooltip");
    pop.addEventListener("mouseenter", () => {
      if (statusCloseTimer) { clearTimeout(statusCloseTimer); statusCloseTimer = null; }
    });
    pop.addEventListener("mouseleave", scheduleCloseStatusPopover);
    document.body.appendChild(pop);
    return pop;
  }

  function renderStatusPopover(svcId) {
    const pop = ensureStatusPopover();
    const metaMap = {
      llm: { name: "Qwen3.8-27B", port: 29101, desc: "多模态对话与 CAD 审图" },
      z_image: { name: "Z-Image-Turbo", port: 29103, desc: "常驻极速文生图" },
      qwen_edit: { name: "Qwen-Image-Edit-2511", port: 29105, desc: "常驻图生图编辑" },
      image: { name: "MiniMax-H3-Image", port: 29106, desc: "4K 文生图与多图编辑（按需）" },
      video: { name: "MiniMax-H3", port: 29102, desc: "文生/图生音视频（含换角与 MTV）" },
      music: { name: "YuE2-3B", port: 29109, desc: "常驻全曲音乐创作与翻唱" },
    };
    const fb = metaMap[svcId] || { name: svcId, port: "-", desc: "" };
    const s = state.services[svcId] || { name: fb.name, port: fb.port, description: fb.desc, state: svcId === "image" ? "standby" : "deploying", online: false };
    const labelMap = { online: "在线", standby: "按需待命", deploying: "加载中", offline: "离线", degraded: "异常" };
    const stText = labelMap[s.state] || s.state;
    const sq = state.telemetry?.concurrency?.by_service?.[svcId];
    const descLine = s.error || s.description || fb.desc || "";
    const modelsLine = Array.isArray(s.models) && s.models.length ? `模型：${s.models.join(", ")}` : "";
    const busyNote = sq && sq.group_busy_by && sq.running === 0 && sq.queued === 0
      ? `<div class="status-pop-note is-warn">同卡共享组 (${esc(sq.group)}) 正被「${esc(sq.group_busy_by)}」占用，新任务将顺延排队</div>`
      : "";
    const tasksHtml = renderActiveTasksList(sq?.tasks, "当前该模型无排队或执行中任务", sq?.external_running || 0, sq?.external_queued || 0);
    pop.innerHTML = `
      <div class="tele-pop-head">
        <span class="tele-pop-title"><span class="status-led ${esc(s.state)}" style="display:inline-block;margin-right:6px"></span>${esc(s.name || fb.name)}</span>
        <span class="tele-pop-meta">:${esc(String(s.port || fb.port))} · ${esc(stText)}${s.online ? ` · ${esc(String(s.latency_ms))}ms` : ""}</span>
      </div>
      ${(descLine || modelsLine) ? `<div class="status-pop-note">${esc(descLine)}${descLine && modelsLine ? "<br>" : ""}${esc(modelsLine)}</div>` : ""}
      ${busyNote}
      <div class="tele-section">
        <div class="tele-sec-head"><span>任务队列详情</span><span class="tele-sec-sub">执行 ${esc(String(sq?.running ?? 0))} · 排队 ${esc(String(sq?.queued ?? 0))}</span></div>
        ${tasksHtml}
      </div>`;
  }

  function openStatusPopover(svcId, pillEl) {
    if (!svcId || !pillEl) return;
    if (statusCloseTimer) { clearTimeout(statusCloseTimer); statusCloseTimer = null; }
    state.statusHoverId = svcId;
    $$("#status-bar .status-pill").forEach(el => el.classList.toggle("is-active", el.dataset.svcId === svcId));
    const pop = ensureStatusPopover();
    renderStatusPopover(svcId);
    pop.classList.remove("hidden");
    const rect = pillEl.getBoundingClientRect();
    const popW = pop.offsetWidth || 350;
    const left = Math.max(12, Math.min(rect.left, window.innerWidth - popW - 12));
    const top = Math.round(rect.bottom + 8);
    pop.style.left = `${left}px`;
    pop.style.top = `${top}px`;
  }

  function closeStatusPopover() {
    if (statusCloseTimer) { clearTimeout(statusCloseTimer); statusCloseTimer = null; }
    state.statusHoverId = "";
    $$("#status-bar .status-pill.is-active").forEach(el => el.classList.remove("is-active"));
    $("#status-popover")?.classList.add("hidden");
  }

  function scheduleCloseStatusPopover() {
    if (statusCloseTimer) clearTimeout(statusCloseTimer);
    statusCloseTimer = setTimeout(closeStatusPopover, 160);
  }

  function initStatusBarHover() {
    const bar = $("#status-bar");
    if (!bar) return;
    bar.addEventListener("mouseover", e => {
      const pill = e.target.closest(".status-pill[data-svc-id]");
      if (pill) openStatusPopover(pill.dataset.svcId, pill);
    });
    bar.addEventListener("focusin", e => {
      const pill = e.target.closest(".status-pill[data-svc-id]");
      if (pill) openStatusPopover(pill.dataset.svcId, pill);
    });
    bar.addEventListener("mouseleave", scheduleCloseStatusPopover);
    bar.addEventListener("focusout", e => {
      const pop = $("#status-popover");
      if (!bar.contains(e.relatedTarget) && (!pop || !pop.contains(e.relatedTarget))) scheduleCloseStatusPopover();
    });
    document.addEventListener("click", e => {
      const pop = $("#status-popover");
      if (state.statusHoverId && !bar.contains(e.target) && (!pop || !pop.contains(e.target))) closeStatusPopover();
    });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && state.statusHoverId) closeStatusPopover();
    });
  }

  async function refreshNpu5Status() {
    if (!state.authenticated) return null;
    try {
      const resp = await apiFetch("/api/npu5/status");
      if (!resp.ok) return null;
      const data = await resp.json();
      state.npu5 = data;
      renderStatusBar();
      document.dispatchEvent(new CustomEvent("srvor:npu5", { detail: data }));
      return data;
    } catch (_) { return null; }
  }

  async function triggerNpu5Switch(mode) {
    const resp = await apiFetch("/api/npu5/switch", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ mode }),
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(data.error || `切换失败 (HTTP ${resp.status})`);
    await refreshNpu5Status();
    return data;
  }

  function normalizeLorasPayload(data) {
    const empty = { t2i: [], i2i: [], image: [], video: [] };
    const byTarget = data?.by_target;
    if (byTarget && typeof byTarget === "object") {
      for (const k of Object.keys(empty)) {
        if (Array.isArray(byTarget[k])) empty[k] = byTarget[k];
      }
      return empty;
    }
    for (const item of (Array.isArray(data?.loras) ? data.loras : [])) {
      if (item && empty[item.target]) empty[item.target].push(item);
    }
    return empty;
  }

  async function loadLoras(force = false) {
    if (!state.authenticated) return null;
    if (!force && state.lorasLoaded) return state.lorasByTarget;
    if (lorasInflight && !force) return lorasInflight;
    lorasInflight = (async () => {
      try {
        const resp = await apiFetch("/api/loras");
        if (!resp.ok) return null;
        const data = await resp.json();
        state.lorasByTarget = normalizeLorasPayload(data);
        state.lorasUpdatedAt = data.updated_at || "";
        state.lorasLoaded = true;
        document.dispatchEvent(new CustomEvent("srvor:loras", {
          detail: { by_target: state.lorasByTarget, updated_at: state.lorasUpdatedAt },
        }));
        return state.lorasByTarget;
      } catch (_) {
        return null;
      } finally {
        lorasInflight = null;
      }
    })();
    return lorasInflight;
  }

  function resolveLoraEl(ref) {
    if (!ref) return null;
    if (typeof ref === "function") return ref();
    return typeof ref === "string" ? $(ref) : ref;
  }

  function resolveScaleBounds(item) {
    const numOr = (v, fb) => (v !== null && v !== undefined && v !== "" && Number.isFinite(Number(v))) ? Number(v) : fb;
    let min = numOr(item?.min_scale, 0);
    let max = numOr(item?.max_scale, 1.5);
    if (min > max) [min, max] = [max, min];
    let rec = numOr(item?.recommended_scale, 1.0);
    rec = Math.min(max, Math.max(min, rec));
    return { min, max, rec: Number(rec.toFixed(2)) };
  }

  function appendLoraTriggerWord(promptEl, word) {
    const ta = resolveLoraEl(promptEl);
    if (!ta || !word) return false;
    const cur = ta.value || "";
    if (cur.toLowerCase().includes(word.toLowerCase())) {
      toast("提示词中已包含该触发词", "info");
      return false;
    }
    if (!cur.trim()) {
      ta.value = word;
    } else if (/[\s,，、;；。.!！:：]$/.test(cur)) {
      ta.value = `${cur}${cur.endsWith(" ") ? "" : " "}${word}`;
    } else {
      ta.value = `${cur}, ${word}`;
    }
    ta.dispatchEvent(new Event("input", { bubbles: true }));
    toast(`已追加触发词：${word}`, "ok");
    return true;
  }

  function buildLoraEffectCardHTML(item, scale, promptEl, stepsEl) {
    const { min, max, rec } = resolveScaleBounds(item);
    const kindText = item.kind === "turbo" ? "Turbo 加速" : "PEFT 热加载";
    const verifyBadge = item.verified === false
      ? `<span class="lora-kind-badge is-unverified">待实测</span>`
      : `<span class="lora-kind-badge is-verified">已实测</span>`;
    const sizeText = Number(item.size_mb) > 0 ? `<span class="lora-kind-badge">${Number(item.size_mb).toFixed(1)} MB</span>` : "";
    const recSteps = Number(item.recommended_steps) || 0;
    const sEl = resolveLoraEl(stepsEl);
    const curSteps = sEl ? Number(sEl.value) : NaN;
    let stepsHtml = "";
    if (recSteps > 0) {
      const mismatch = sEl && Number.isFinite(curSteps) && curSteps > 0 && curSteps !== recSteps;
      const canApply = mismatch && !sEl.disabled && !sEl.readOnly;
      stepsHtml = `<div class="lora-steps-hint">
        <span>推荐推理步数：<strong>${recSteps} 步</strong>${mismatch ? `（当前为 ${curSteps} 步）` : ""}</span>
        ${canApply ? `<button type="button" class="btn btn-sm lora-apply-steps-btn">设为 ${recSteps} 步</button>` : ""}
      </div>`;
    }
    let verifyHtml = "";
    if (item.verified === false) {
      verifyHtml = `<div class="lora-verify-note">⚠️ ${esc(item.verify_note || "该适配器待在线实测，请结合出图效果微调权重。")}</div>`;
    } else if (item.verify_note) {
      verifyHtml = `<div class="lora-verify-note is-ok">✓ ${esc(item.verify_note)}</div>`;
    }
    const promptVal = (resolveLoraEl(promptEl)?.value || "").toLowerCase();
    const triggers = Array.isArray(item.trigger_words) ? item.trigger_words.filter(Boolean) : [];
    const triggerHtml = triggers.length ? `<div class="lora-trigger-wrap">
      <span class="lora-trigger-title">触发词（点击一键追加到描述词末尾）：</span>
      <div class="lora-trigger-list">${triggers.map(w => {
        const present = promptVal.includes(String(w).toLowerCase());
        return `<button type="button" class="lora-trigger-btn ${present ? "is-present" : ""}" data-trigger="${esc(w)}" title="点击追加：${esc(w)}">${present ? "✓ " : "+ "}${esc(w)}</button>`;
      }).join("")}</div>
    </div>` : "";
    return `<div class="lora-card-badges">
        <span class="lora-effect-tag">✨ ${esc(item.effect || item.name)}</span>
        <span class="lora-kind-badge">${kindText}</span>${verifyBadge}${sizeText}
      </div>
      <div class="lora-card-desc">${esc(item.description || item.effect || "")}</div>
      ${stepsHtml}
      ${verifyHtml}
      <div class="lora-scale-row">
        <span class="lora-scale-label">权重强度</span>
        <input type="range" class="lora-scale-range" min="${min}" max="${max}" step="0.05" value="${scale}" />
        <input type="number" class="lora-scale-num" min="${min}" max="${max}" step="0.05" value="${scale}" />
        <button type="button" class="btn btn-sm lora-scale-reset" title="恢复推荐权重 ${rec}">推荐 ${rec}</button>
      </div>
      ${triggerHtml}`;
  }

  function bindLoraCardEvents(cardEl, item, ctx) {
    const { min, max, rec } = resolveScaleBounds(item);
    const rangeEl = $(".lora-scale-range", cardEl);
    const numEl = $(".lora-scale-num", cardEl);
    const resetBtn = $(".lora-scale-reset", cardEl);
    const stepsBtn = $(".lora-apply-steps-btn", cardEl);
    const applyScale = val => {
      ctx.setScale(val);
      if (rangeEl) rangeEl.value = String(val);
      if (numEl) numEl.value = String(val);
      ctx.notify(item);
    };
    rangeEl?.addEventListener("input", () => applyScale(Number(rangeEl.value)));
    numEl?.addEventListener("input", () => {
      const v = Number(numEl.value);
      if (Number.isFinite(v) && v >= min && v <= max) {
        ctx.setScale(Number(v.toFixed(2)));
        if (rangeEl) rangeEl.value = String(v);
        ctx.notify(item);
      }
    });
    numEl?.addEventListener("change", () => {
      let v = Number(numEl.value);
      if (!Number.isFinite(v)) v = rec;
      v = Number(Math.min(max, Math.max(min, v)).toFixed(2));
      applyScale(v);
    });
    resetBtn?.addEventListener("click", () => applyScale(rec));
    stepsBtn?.addEventListener("click", () => {
      const sEl = resolveLoraEl(ctx.stepsEl);
      if (!sEl || sEl.disabled || sEl.readOnly) return;
      sEl.value = String(item.recommended_steps);
      sEl.dispatchEvent(new Event("input", { bubbles: true }));
      sEl.dispatchEvent(new Event("change", { bubbles: true }));
      toast(`已将推理步数设为推荐值 ${item.recommended_steps} 步`, "ok");
      ctx.renderCard();
    });
    $$(".lora-trigger-btn", cardEl).forEach(btn => {
      btn.addEventListener("click", () => {
        appendLoraTriggerWord(ctx.promptEl, btn.dataset.trigger);
        ctx.syncTriggerStates();
      });
    });
  }

  function mountLoraPicker({ container, target, promptEl, stepsEl = null, taskFilter = "", includeKinds = null, onChange = null } = {}) {
    const host = resolveLoraEl(container);
    if (!host) return { getSelection: () => ({ lora_id: "", lora_scale: null }), clear: () => {}, setTaskFilter: () => {} };
    let currentTaskFilter = taskFilter || "";
    let selectedId = "";
    let currentScale = null;
    host.innerHTML = `<div class="lora-picker-box">
      <div class="lora-picker-head">
        <span class="lora-picker-title">🎨 LoRA 风格 / 增强适配器（选填）</span>
        <div class="lora-picker-tools">
          <span class="lora-count-pill"></span>
          <button type="button" class="btn btn-sm lora-refresh-btn">刷新</button>
        </div>
      </div>
      <select class="lora-select"></select>
      <div class="lora-empty-tip hidden"></div>
      <div class="lora-effect-card hidden"></div>
    </div>`;
    const boxEl = $(".lora-picker-box", host);
    const selectEl = $(".lora-select", host);
    const countPill = $(".lora-count-pill", host);
    const emptyTip = $(".lora-empty-tip", host);
    const cardEl = $(".lora-effect-card", host);
    const refreshBtn = $(".lora-refresh-btn", host);
    const getFiltered = () => ((state.lorasByTarget && state.lorasByTarget[target]) || []).filter(item => {
      if (!item || !item.id || item.enabled === false) return false;
      if (Array.isArray(includeKinds) && includeKinds.length && !includeKinds.includes(item.kind || "peft")) return false;
      if (currentTaskFilter && Array.isArray(item.tasks) && item.tasks.length && !item.tasks.includes(currentTaskFilter)) return false;
      return true;
    });
    const notify = item => {
      if (typeof onChange === "function") onChange({ lora_id: selectedId, lora_scale: selectedId ? Number(currentScale) : null, item: item || null });
    };
    const syncTriggerStates = () => {
      const val = (resolveLoraEl(promptEl)?.value || "").toLowerCase();
      $$(".lora-trigger-btn", cardEl).forEach(b => {
        const w = b.dataset.trigger || "";
        const present = !!w && val.includes(w.toLowerCase());
        b.classList.toggle("is-present", present);
        b.textContent = `${present ? "✓ " : "+ "}${w}`;
      });
    };
    const renderCard = () => {
      const item = getFiltered().find(x => x.id === selectedId);
      if (!item) { cardEl.classList.add("hidden"); cardEl.innerHTML = ""; return; }
      const { min, max, rec } = resolveScaleBounds(item);
      if (!Number.isFinite(currentScale)) currentScale = rec;
      currentScale = Number(Math.min(max, Math.max(min, currentScale)).toFixed(2));
      cardEl.classList.remove("hidden");
      cardEl.innerHTML = buildLoraEffectCardHTML(item, currentScale, promptEl, stepsEl);
      bindLoraCardEvents(cardEl, item, { promptEl, stepsEl, setScale: v => { currentScale = v; }, notify, renderCard, syncTriggerStates });
    };
    const populateSelect = () => {
      const items = getFiltered();
      const prevId = selectedId;
      selectEl.innerHTML = "";
      if (!items.length) {
        const opt = document.createElement("option");
        opt.value = "";
        opt.textContent = state.lorasLoaded ? "当前底座暂无可用 LoRA（使用原生模型）" : "正在加载可用 LoRA 列表...";
        selectEl.appendChild(opt);
        selectEl.disabled = true;
        countPill.textContent = state.lorasLoaded ? "0 个可用" : "加载中";
        emptyTip.textContent = state.lorasLoaded ? "当前底座或任务模式下暂无已启用 LoRA，将使用原生底座模型。" : "正在获取可用 LoRA 清单…";
        emptyTip.classList.remove("hidden");
        if (prevId) { selectedId = ""; currentScale = null; renderCard(); notify(null); }
        else renderCard();
        return;
      }
      selectEl.disabled = false;
      emptyTip.classList.add("hidden");
      countPill.textContent = `${items.length} 个可用`;
      const noneOpt = document.createElement("option");
      noneOpt.value = "";
      noneOpt.textContent = "不使用 LoRA（原生底座模型）";
      selectEl.appendChild(noneOpt);
      for (const item of items) {
        const opt = document.createElement("option");
        opt.value = item.id;
        opt.textContent = `${item.name} — ${item.effect || item.id}${item.verified === false ? "（待实测）" : ""}`;
        opt.title = `${item.name}：${item.effect || ""}${item.description ? " | " + item.description : ""}${item.verify_note ? " (" + item.verify_note + ")" : ""}`;
        selectEl.appendChild(opt);
      }
      if (prevId && items.some(x => x.id === prevId)) {
        selectEl.value = prevId;
        renderCard();
      } else if (prevId) {
        selectedId = ""; currentScale = null; selectEl.value = "";
        renderCard(); notify(null);
      } else {
        selectEl.value = ""; renderCard();
      }
    };
    selectEl.addEventListener("change", () => {
      selectedId = selectEl.value;
      const item = getFiltered().find(x => x.id === selectedId) || null;
      currentScale = item ? resolveScaleBounds(item).rec : null;
      renderCard(); notify(item);
    });
    refreshBtn.addEventListener("click", async () => {
      refreshBtn.disabled = true; refreshBtn.textContent = "刷新中...";
      await loadLoras(true);
      refreshBtn.disabled = false; refreshBtn.textContent = "刷新";
      toast("已刷新可用 LoRA 列表", "ok");
    });
    resolveLoraEl(promptEl)?.addEventListener("input", syncTriggerStates);
    resolveLoraEl(stepsEl)?.addEventListener("change", () => { if (selectedId) renderCard(); });
    const onLoras = () => { if (!document.body.contains(boxEl)) { document.removeEventListener("srvor:loras", onLoras); return; } populateSelect(); };
    document.addEventListener("srvor:loras", onLoras);
    if (state.authenticated && !state.lorasLoaded) loadLoras(false);
    populateSelect();
    return {
      getSelection: () => ({ lora_id: selectedId, lora_scale: selectedId ? Number(currentScale) : null }),
      clear: (opts = {}) => { const had = !!selectedId; selectedId = ""; currentScale = null; selectEl.value = ""; renderCard(); if (had && !opts?.silent) notify(null); },
      setTaskFilter: t => { const next = t || ""; if (next === currentTaskFilter) return; currentTaskFilter = next; populateSelect(); },
    };
  }

  function formatLoraChip(params) {
    if (!params?.lora_name && !params?.lora_id) return "";
    const name = params.lora_name || params.lora_id;
    const scale = typeof params.lora_scale === "number" ? ` · 权重 ${params.lora_scale}` : "";
    const tip = params.lora_effect ? ` title="${esc(params.lora_effect)}"` : "";
    return `<span class="task-meta-chip lora-chip"${tip}>🎨 LoRA <strong>${esc(name)}${scale}</strong></span>`;
  }

  function switchTab(tab, opts = {}) {
    const path = PAGE_ROUTES[tab];
    if (!path) return;
    if (state.currentPage === tab) {
      document.dispatchEvent(new CustomEvent("srvor:tab", { detail: tab }));
      if (opts && Object.keys(opts).length) {
        document.dispatchEvent(new CustomEvent("srvor:tab-action", { detail: { tab, ...opts } }));
      }
      return;
    }
    const params = new URLSearchParams();
    if (opts && opts.autoLoad4K) params.set("auto_load_4k", "1");
    const qs = params.toString();
    window.location.assign(qs ? `${path}?${qs}` : path);
  }

  async function compressImageFile(file, opts = {}) {
    const lossless = Boolean(opts.lossless);
    const maxSide = opts.maxSide || 1920;
    const keepBytes = opts.keepBytes || (350 * 1024);
    const quality = opts.quality || 0.86;
    const origSize = file.size || 0;
    const preview = URL.createObjectURL(file);
    if (lossless) {
      return { file, preview, origSize, finalSize: origSize, compressed: false, mode: "raw" };
    }
    try {
      const img = await new Promise((res, rej) => {
        const el = new Image();
        el.onload = () => res(el);
        el.onerror = rej;
        el.src = preview;
      });
      const w = img.naturalWidth || img.width || 0;
      const h = img.naturalHeight || img.height || 0;
      const longest = Math.max(w, h);
      if (!longest || (origSize < keepBytes && longest <= maxSide)) {
        return { file, preview, origSize, finalSize: origSize, compressed: false, mode: "keep", width: w, height: h };
      }
      const scale = longest > maxSide ? maxSide / longest : 1;
      const tw = Math.max(1, Math.round(w * scale));
      const th = Math.max(1, Math.round(h * scale));
      const canvas = document.createElement("canvas");
      canvas.width = tw;
      canvas.height = th;
      const ctx = canvas.getContext("2d");
      if (!ctx) return { file, preview, origSize, finalSize: origSize, compressed: false, mode: "fallback" };
      ctx.fillStyle = "#ffffff";
      ctx.fillRect(0, 0, tw, th);
      ctx.imageSmoothingEnabled = true;
      ctx.imageSmoothingQuality = "high";
      ctx.drawImage(img, 0, 0, tw, th);
      const blob = await new Promise(res => canvas.toBlob(res, "image/jpeg", quality));
      if (!blob || blob.size >= origSize) {
        return { file, preview, origSize, finalSize: origSize, compressed: false, mode: "fallback", width: w, height: h };
      }
      const base = (file.name || "ref").replace(/\.[^.]+$/, "");
      const optFile = new File([blob], `${base}.jpg`, { type: "image/jpeg" });
      return { file: optFile, preview, origSize, finalSize: optFile.size, compressed: true, mode: "opt", width: tw, height: th };
    } catch (_) {
      return { file, preview, origSize, finalSize: origSize, compressed: false, mode: "fallback" };
    }
  }

  function showLogin() {
    state.authenticated = false;
    state.lorasLoaded = false;
    closeTelemetryPopover(true);
    closeStatusPopover();
    $("#auth-overlay").classList.remove("hidden");
    $("#app-shell").classList.add("hidden");
    if (state.statusTimer) clearInterval(state.statusTimer);
    if (state.telemetryTimer) clearInterval(state.telemetryTimer);
  }

  function showApp() {
    state.authenticated = true;
    $("#auth-overlay").classList.add("hidden");
    $("#app-shell").classList.remove("hidden");
    refreshStatus();
    refreshTelemetry();
    loadLoras(true);
    if (state.statusTimer) clearInterval(state.statusTimer);
    state.statusTimer = setInterval(refreshStatus, 10000);
    if (state.telemetryTimer) clearInterval(state.telemetryTimer);
    state.telemetryTimer = setInterval(() => {
      if (!document.hidden) refreshTelemetry();
    }, 5000);
    document.dispatchEvent(new CustomEvent("srvor:ready"));
  }

  function closeLightbox() {
    const lb = $("#lightbox");
    const box = $("#lightbox-content");
    if (box) {
      box.querySelectorAll("video, audio").forEach(v => { try { v.pause(); } catch (_) {} });
      box.innerHTML = "";
    }
    if (lb) lb.classList.add("hidden");
  }

  function openLightbox(html, opts = {}) {
    const box = $("#lightbox-content");
    const tmp = document.createElement("div");
    tmp.innerHTML = html || "";
    const imgEl = tmp.querySelector("img");
    let dlUrl = opts.downloadUrl || "";
    let filename = opts.filename || "";
    if (!dlUrl && imgEl) {
      const rawSrc = imgEl.getAttribute("src") || imgEl.src || "";
      if (rawSrc) {
        dlUrl = rawSrc.startsWith("/outputs/")
          ? `${rawSrc}${rawSrc.includes("?") ? "&" : "?"}download=1`
          : rawSrc;
        if (!filename) {
          try {
            const u = new URL(rawSrc, window.location.origin);
            filename = decodeURIComponent(u.pathname.split("/").pop() || "");
          } catch (_) {}
        }
      }
    }
    if (!filename) filename = "srvor_image.png";
    const titleText = opts.title || filename;
    const dlIcon = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>`;
    const dlBtn = dlUrl
      ? `<a class="btn btn-sm btn-primary" href="${esc(dlUrl)}" download="${esc(filename)}">${dlIcon}<span>下载原文件</span></a>`
      : "";
    box.innerHTML = `
      <div class="lightbox-stage">
        <div class="lightbox-media">${html}</div>
        <div class="lightbox-bar">
          <span class="lightbox-meta" title="${esc(titleText)}">${esc(titleText)}</span>
          <div class="lightbox-actions">
            ${dlBtn}
            <button type="button" class="btn btn-sm" data-lightbox-close="1">关闭 (Esc)</button>
          </div>
        </div>
      </div>`;
    $("#lightbox").classList.remove("hidden");
  }

  let galleryPickerState = null;

  function ensureGalleryPickerModal() {
    let ov = $("#gallery-picker-overlay");
    if (ov) return ov;
    ov = document.createElement("div");
    ov.id = "gallery-picker-overlay";
    ov.className = "gal-picker-overlay hidden";
    ov.innerHTML = `
      <div class="gal-picker-modal" role="dialog" aria-modal="true" aria-labelledby="gal-picker-title">
        <div class="gal-picker-head">
          <div class="gal-picker-title-wrap">
            <h3 id="gal-picker-title">从作品画廊选择图片</h3>
            <span id="gal-picker-sub" class="gal-picker-sub"></span>
          </div>
          <div class="gal-picker-tools">
            <input id="gal-picker-search" class="gal-picker-search" type="search" placeholder="搜索提示词 / 文件名 / 模型…" />
            <button type="button" id="gal-picker-refresh" class="btn btn-sm">刷新画廊</button>
            <button type="button" id="gal-picker-close" class="btn btn-sm">关闭 (Esc)</button>
          </div>
        </div>
        <div class="gal-picker-body">
          <div class="gal-picker-left"><div id="gal-picker-grid" class="gal-picker-grid"></div></div>
          <div id="gal-picker-preview" class="gal-picker-preview"></div>
        </div>
        <div class="gal-picker-footer">
          <div id="gal-picker-sel-strip" class="gal-picker-sel-strip"></div>
          <div class="row" style="gap:8px;flex-wrap:wrap">
            <button type="button" id="gal-picker-clear" class="btn btn-sm">清空已选</button>
            <button type="button" id="gal-picker-cancel" class="btn btn-sm">取消</button>
            <button type="button" id="gal-picker-confirm" class="btn btn-sm btn-primary">确认使用</button>
          </div>
        </div>
      </div>`;
    document.body.appendChild(ov);

    ov.addEventListener("click", e => { if (e.target === ov) closeGalleryImagePicker(); });
    $("#gal-picker-close", ov).addEventListener("click", closeGalleryImagePicker);
    $("#gal-picker-cancel", ov).addEventListener("click", closeGalleryImagePicker);
    $("#gal-picker-search", ov).addEventListener("input", () => renderGalleryPickerModal());
    $("#gal-picker-refresh", ov).addEventListener("click", () => loadGalleryPickerImages());
    $("#gal-picker-clear", ov).addEventListener("click", () => {
      if (!galleryPickerState) return;
      galleryPickerState.selected = [];
      renderGalleryPickerModal();
    });
    $("#gal-picker-confirm", ov).addEventListener("click", () => {
      if (!galleryPickerState) return;
      const picked = galleryPickerState.selected.slice();
      const cb = galleryPickerState.onConfirm;
      closeGalleryImagePicker();
      if (typeof cb === "function") cb(picked);
    });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && !ov.classList.contains("hidden") && $("#lightbox")?.classList.contains("hidden")) {
        closeGalleryImagePicker();
      }
    });
    return ov;
  }

  function closeGalleryImagePicker() {
    $("#gallery-picker-overlay")?.classList.add("hidden");
  }

  async function openGalleryImagePicker(opts = {}) {
    const ov = ensureGalleryPickerModal();
    const maxSelect = Math.max(1, Number(opts.maxSelect) || 2);
    const externalCount = Math.max(0, Number(opts.externalCount) || 0);
    const maxGal = Math.max(0, maxSelect - externalCount);
    const existing = Array.isArray(opts.existingFilenames) ? opts.existingFilenames.filter(Boolean) : [];
    galleryPickerState = {
      maxSelect,
      externalCount,
      maxGal,
      existing,
      onConfirm: opts.onConfirm || null,
      items: [],
      selected: [],
      activeItem: null,
      loading: true,
      errMsg: "",
    };
    $("#gal-picker-title", ov).textContent = opts.title || "从作品画廊选择参考图";
    $("#gal-picker-search", ov).value = "";
    ov.classList.remove("hidden");
    renderGalleryPickerModal();
    await loadGalleryPickerImages();
  }

  async function loadGalleryPickerImages() {
    const st = galleryPickerState;
    if (!st) return;
    st.loading = true;
    st.errMsg = "";
    renderGalleryPickerModal();
    try {
      const resp = await apiFetch("/api/gallery?type=images");
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      const items = (data.items || []).filter(it => it && it.media_type === "images");
      st.items = items;
      const keepNames = st.selected.length ? st.selected.map(x => x.filename) : st.existing;
      st.selected = [];
      for (const fn of keepNames) {
        if (st.selected.length >= st.maxGal) break;
        const found = items.find(it => it.filename === fn);
        if (found) st.selected.push(found);
      }
      if (st.activeItem) {
        st.activeItem = items.find(it => it.filename === st.activeItem.filename) || null;
      }
      if (!st.activeItem) st.activeItem = st.selected[0] || items[0] || null;
    } catch (err) {
      st.errMsg = err.message || "加载作品画廊失败";
    } finally {
      st.loading = false;
      renderGalleryPickerModal();
    }
  }

  function toggleGalleryPickerItem(item, replaceLast) {
    const st = galleryPickerState;
    if (!st || !item) return;
    const idx = st.selected.findIndex(x => x.filename === item.filename);
    if (idx >= 0) {
      st.selected.splice(idx, 1);
      return;
    }
    if (st.maxGal <= 0) {
      toast(`已选满 ${st.maxSelect} 张参考图，请先移除部分本地上传图片`, "err");
      return;
    }
    if (st.selected.length >= st.maxGal) {
      if (replaceLast) {
        st.selected.pop();
        st.selected.push(item);
        return;
      }
      toast(`最多可选择 ${st.maxSelect} 张参考图${st.externalCount > 0 ? `（含本地 ${st.externalCount} 张）` : ""}`, "err");
      return;
    }
    st.selected.push(item);
  }

  function renderGalleryPickerModal() {
    const ov = $("#gallery-picker-overlay");
    const st = galleryPickerState;
    if (!ov || !st) return;

    const kw = ($("#gal-picker-search", ov)?.value || "").trim().toLowerCase();
    const filtered = st.items.filter(it => {
      if (!kw) return true;
      return `${it.filename || ""} ${it.prompt || ""} ${it.model || ""}`.toLowerCase().includes(kw);
    });
    const totalPicked = st.selected.length + st.externalCount;
    $("#gal-picker-sub", ov).textContent = `共 ${st.items.length} 张 · 已选 ${totalPicked}/${st.maxSelect} 张${st.externalCount > 0 ? `（含本地 ${st.externalCount} 张）` : ""}`;

    const grid = $("#gal-picker-grid", ov);
    if (st.loading) {
      grid.innerHTML = `<div class="gal-picker-empty">正在加载作品画廊图片…</div>`;
    } else if (st.errMsg) {
      grid.innerHTML = `<div class="gal-picker-empty">加载失败：${esc(st.errMsg)}</div>`;
    } else if (!filtered.length) {
      grid.innerHTML = `<div class="gal-picker-empty">${st.items.length ? "未找到匹配的图片，请尝试清空搜索关键词" : "作品画廊暂无图片，可先到文生图/图生图页面创作"}</div>`;
    } else {
      grid.innerHTML = filtered.map(it => {
        const selIdx = st.selected.findIndex(x => x.filename === it.filename);
        const isSel = selIdx >= 0;
        const isAct = st.activeItem?.filename === it.filename;
        const cap = (it.prompt || "").trim() || it.filename;
        return `
          <div class="gal-picker-card ${isSel ? "is-selected" : ""} ${isAct ? "is-active" : ""}" data-fn="${esc(it.filename)}">
            <div class="gal-picker-thumb">
              <img src="${esc(it.thumb_url || it.url)}" alt="${esc(it.filename)}" loading="lazy" decoding="async" />
              <button type="button" class="gal-picker-badge" data-toggle="${esc(it.filename)}" title="${isSel ? "取消选中" : "选中此图"}">${isSel ? selIdx + 1 : ""}</button>
              ${it.model ? `<span class="gal-picker-model-tag">${esc(it.model)}</span>` : ""}
            </div>
            <div class="gal-picker-caption" title="${esc(cap)}">${esc(cap)}</div>
          </div>`;
      }).join("");
      grid.querySelectorAll(".gal-picker-card").forEach(card => {
        const item = st.items.find(x => x.filename === card.dataset.fn);
        card.addEventListener("click", () => {
          if (!item) return;
          st.activeItem = item;
          if (!st.selected.some(x => x.filename === item.filename) && st.selected.length < st.maxGal) {
            toggleGalleryPickerItem(item, false);
          }
          renderGalleryPickerModal();
        });
      });
      grid.querySelectorAll("[data-toggle]").forEach(btn => {
        btn.addEventListener("click", e => {
          e.stopPropagation();
          const item = st.items.find(x => x.filename === btn.dataset.toggle);
          if (!item) return;
          st.activeItem = item;
          toggleGalleryPickerItem(item, false);
          renderGalleryPickerModal();
        });
      });
    }

    renderGalleryPickerPreview(ov, st);
    const strip = $("#gal-picker-sel-strip", ov);
    strip.innerHTML = st.selected.map((it, idx) => `
      <div class="gal-picker-sel-mini" data-focus="${esc(it.filename)}" title="#${idx + 1} ${esc(it.filename)}">
        <img src="${esc(it.thumb_url || it.url)}" alt="${esc(it.filename)}" />
        <button type="button" data-rm="${esc(it.filename)}" title="移除">×</button>
      </div>`).join("") + `<span style="font-size:12px;color:var(--text-muted)">已选 <strong>${st.selected.length}</strong> 张画廊图${st.externalCount > 0 ? ` + ${st.externalCount} 张本地图` : ""}</span>`;
    strip.querySelectorAll("[data-focus]").forEach(el => el.addEventListener("click", () => {
      const item = st.items.find(x => x.filename === el.dataset.focus);
      if (item) { st.activeItem = item; renderGalleryPickerModal(); }
    }));
    strip.querySelectorAll("[data-rm]").forEach(btn => btn.addEventListener("click", e => {
      e.stopPropagation();
      st.selected = st.selected.filter(x => x.filename !== btn.dataset.rm);
      renderGalleryPickerModal();
    }));
    $("#gal-picker-confirm", ov).textContent = `确认使用 (${st.selected.length} 张)`;
  }

  function renderGalleryPickerPreview(ov, st) {
    const box = $("#gal-picker-preview", ov);
    const item = st.activeItem;
    if (!item) {
      box.innerHTML = `<div class="gal-picker-empty">点击左侧任意图片即可在此高清预览与查看提示词</div>`;
      return;
    }
    const selIdx = st.selected.findIndex(x => x.filename === item.filename);
    const isSel = selIdx >= 0;
    const isFull = !isSel && st.selected.length >= st.maxGal;
    const toggleLabel = isSel ? `✕ 取消选中 (#${selIdx + 1})` : (isFull && st.maxGal > 0 ? "⇄ 替换最后一张" : "✓ 选中此图");
    const created = item.created_at ? String(item.created_at).slice(0, 16).replace("T", " ") : "";
    box.innerHTML = `
      <div class="gal-picker-stage" id="gal-prev-stage" title="点击全屏放大查看原图">
        <img src="${esc(item.url)}" alt="${esc(item.filename)}" />
        <span class="gal-picker-stage-tip">🔍 点击放大预览</span>
      </div>
      <div class="gal-picker-meta">
        <div class="gal-picker-meta-chips">
          ${item.model ? `<span class="task-meta-chip">${esc(item.model)}</span>` : ""}
          ${item.size_bytes ? `<span class="task-meta-chip">${esc(formatBytes(item.size_bytes))}</span>` : ""}
          ${created ? `<span class="task-meta-chip">${esc(created)}</span>` : ""}
        </div>
        <div style="font-size:11.5px;color:var(--text-muted);word-break:break-all">${esc(item.filename)}</div>
        ${item.prompt ? `<div class="gal-picker-prompt">${esc(item.prompt)}</div>` : ""}
      </div>
      <div class="gal-picker-preview-actions">
        <button type="button" id="gal-prev-toggle" class="btn btn-sm ${isSel ? "" : "btn-primary"}">${toggleLabel}</button>
        <button type="button" id="gal-prev-zoom" class="btn btn-sm">🔍 放大看原图</button>
      </div>`;
    const openZoom = () => openLightbox(`<img src="${esc(item.url)}" alt="${esc(item.filename)}" />`, { title: item.prompt || item.filename, filename: item.filename });
    $("#gal-prev-stage", box).addEventListener("click", openZoom);
    $("#gal-prev-zoom", box).addEventListener("click", openZoom);
    $("#gal-prev-toggle", box).addEventListener("click", () => {
      toggleGalleryPickerItem(item, isFull);
      renderGalleryPickerModal();
    });
  }

  function initTheme() {
    const saved = localStorage.getItem("srvor_theme") || "dark";
    applyTheme(saved);
    $("#theme-toggle-btn").addEventListener("click", () => {
      const next = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
      applyTheme(next);
    });
  }

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    localStorage.setItem("srvor_theme", theme);
    $("#theme-toggle-btn").textContent = theme === "dark" ? "浅色模式" : "暗色模式";
  }

  function initNav() {
    if (window.location.pathname === "/") {
      window.history.replaceState(null, "", `/chat${window.location.search}${window.location.hash}`);
    }
  }

  async function boot() {
    initTheme();
    initNav();
    initTelemetryHover();
    initStatusBarHover();
    $("#lightbox").addEventListener("click", e => {
      if (e.target.id === "lightbox" || e.target.closest("[data-lightbox-close]")) closeLightbox();
    });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && !$("#lightbox").classList.contains("hidden")) closeLightbox();
    });
    $("#refresh-status-btn").addEventListener("click", () => {
      Promise.all([refreshStatus(), refreshTelemetry(true)]).then(() => toast("已刷新六大模型健康与硬件遥测状态", "ok"));
    });
    $("#logout-btn").addEventListener("click", async () => {
      await fetch("/api/auth/logout", { method: "POST", credentials: "same-origin" });
      showLogin();
    });
    $("#login-form").addEventListener("submit", async e => {
      e.preventDefault();
      const key = $("#access-key-input").value.trim();
      $("#login-error").textContent = "";
      try {
        const resp = await fetch("/api/auth/login", {
          method: "POST", headers: { "Content-Type": "application/json" }, credentials: "same-origin",
          body: JSON.stringify({ access_key: key }),
        });
        const data = await resp.json();
        if (!resp.ok) { $("#login-error").textContent = data.error || "登录失败"; return; }
        $("#access-key-input").value = "";
        showApp();
      } catch (err) { $("#login-error").textContent = "网络异常：" + err.message; }
    });
    const r = await fetch("/api/auth/session", { credentials: "same-origin" });
    const d = await r.json();
    if (d.authenticated) showApp(); else showLogin();
  }

  document.addEventListener("DOMContentLoaded", boot);
  return {
    PAGE_ROUTES,
    state, $, $$, esc, renderMarkdown, toast,
    formatDuration, formatSec, formatBytes,
    apiFetch, openLightbox, closeLightbox, openGalleryImagePicker, switchTab,
    refreshStatus, refreshTelemetry, refreshNpu5Status, triggerNpu5Switch,
    loadLoras, mountLoraPicker, formatLoraChip,
    compressImageFile,
  };
})();
