window.SRVOR = (() => {
  const PAGE_ROUTES = {
    chat: "/chat",
    t2i: "/t2i",
    i2i: "/i2i",
    image: "/image",
    video: "/video",
    gallery: "/gallery",
    api: "/api-docs",
  };
  const state = {
    authenticated: false,
    currentPage: document.body?.dataset?.page || "chat",
    services: {},
    npu5: null,
    defaults: { turbo_fl2v_path: "", turbo_ref2v_path: "" },
    statusTimer: null,
  };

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
    const order = [
      ["llm", "Qwen3.8"],
      ["z_image", "文生图"],
      ["qwen_edit", "图生图"],
      ["image", "4K精绘"],
      ["video", "音视频"],
    ];
    const labelMap = { online: "在线", standby: "按需待命", deploying: "加载中", offline: "离线", degraded: "异常" };
    const n5 = state.npu5;
    bar.innerHTML = order.map(([id, shortName]) => {
      const s = state.services[id] || { name: shortName, port: "-", state: id === "image" ? "standby" : "deploying", online: false };
      let stText = labelMap[s.state] || s.state;
      if (id === "qwen_edit" && !s.online && n5 && n5.available && n5.weights_ready && !n5.weights_ready.qwen_edit) {
        stText = "待下载";
      }
      const lat = s.online ? ` ${s.latency_ms}ms` : "";
      const pillCls = s.state === "standby" ? "status-pill is-standby" : "status-pill";
      const tip = `${s.name || shortName} (:${s.port}) · ${s.error || (s.models || []).join(", ") || stText}`;
      return `<div class="${pillCls}" title="${esc(tip)}">
        <span class="status-led ${esc(s.state)}"></span>
        <strong>${esc(shortName)}</strong>
        <span>${esc(stText)}${lat}</span>
      </div>`;
    }).join("");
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
    $("#auth-overlay").classList.remove("hidden");
    $("#app-shell").classList.add("hidden");
    if (state.statusTimer) clearInterval(state.statusTimer);
  }

  function showApp() {
    state.authenticated = true;
    $("#auth-overlay").classList.add("hidden");
    $("#app-shell").classList.remove("hidden");
    refreshStatus();
    if (state.statusTimer) clearInterval(state.statusTimer);
    state.statusTimer = setInterval(refreshStatus, 10000);
    document.dispatchEvent(new CustomEvent("srvor:ready"));
  }

  function closeLightbox() {
    const lb = $("#lightbox");
    const box = $("#lightbox-content");
    if (box) {
      box.querySelectorAll("video").forEach(v => { try { v.pause(); } catch (_) {} });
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
    $("#lightbox").addEventListener("click", e => {
      if (e.target.id === "lightbox" || e.target.closest("[data-lightbox-close]")) closeLightbox();
    });
    document.addEventListener("keydown", e => {
      if (e.key === "Escape" && !$("#lightbox").classList.contains("hidden")) closeLightbox();
    });
    $("#refresh-status-btn").addEventListener("click", () => refreshStatus().then(() => toast("已刷新五大模型健康状态", "ok")));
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
    apiFetch, openLightbox, closeLightbox, switchTab,
    refreshStatus, refreshNpu5Status, triggerNpu5Switch,
    compressImageFile,
  };
})();
