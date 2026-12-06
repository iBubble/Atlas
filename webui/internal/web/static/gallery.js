(() => {
  const { $, esc, toast, formatBytes, apiFetch, openLightbox } = window.SRVOR;
  const initQuery = new URLSearchParams(window.location.search);
  const initFilter = (initQuery.get("type") || initQuery.get("kind") || "").trim();
  let filterType = ["images", "videos", "music"].includes(initFilter) ? initFilter : "";
  let currentItems = [];
  let isBatchDownloading = false;
  const selectedKeys = new Set();
  const HOVER_PLAY_DELAY_MS = 140;
  const HOVER_IMAGE_DELAY_MS = 150;
  const hoverTimers = new WeakMap();
  const hoverTokens = new WeakMap();
  const imageHoverTimers = new WeakMap();
  const imageHoverTokens = new WeakMap();
  const stageHoverTimers = new WeakMap();
  let activeHoverVideo = null;
  let globalLifecycleBound = false;

  const ICON_IMAGE = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><polyline points="21 15 16 10 5 21"/></svg>`;
  const ICON_VIDEO = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="23 7 16 12 23 17 23 7"/><rect x="1" y="5" width="15" height="14" rx="2"/></svg>`;
  const ICON_MUSIC = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 18V5l12-2v13"/><circle cx="6" cy="18" r="3"/><circle cx="18" cy="16" r="3"/></svg>`;
  const ICON_DOWNLOAD = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>`;

  function isMusicItem(it) {
    return it.media_type === "music" || it.kind === "music";
  }

  function formatAudioDuration(sec) {
    const n = Number(sec);
    if (!Number.isFinite(n) || n <= 0) return "";
    const m = Math.floor(n / 60);
    const s = (n % 60).toFixed(1).replace(/\.0$/, "");
    return m > 0 ? `${m}分${s}秒` : `${s}秒`;
  }

  async function copyGalleryText(text, label) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(String(text || ""));
      } else {
        const ta = document.createElement("textarea");
        ta.value = String(text || "");
        ta.setAttribute("readonly", "");
        ta.style.position = "fixed";
        ta.style.top = "-9999px";
        document.body.appendChild(ta);
        ta.select();
        document.execCommand("copy");
        ta.remove();
      }
      toast(`已复制${label || ""}`, "ok");
    } catch (err) { toast("复制失败：" + err.message, "err"); }
  }

  function itemKey(mediaType, filename) {
    return `${mediaType}/${filename}`;
  }

  function buildDownloadUrl(url) {
    if (!url) return "";
    return `${url}${url.includes("?") ? "&" : "?"}download=1`;
  }

  function triggerBrowserDownload(url, filename) {
    const a = document.createElement("a");
    a.href = url;
    if (filename) a.download = filename;
    a.style.display = "none";
    document.body.appendChild(a);
    a.click();
    a.remove();
  }

  function parseDispositionFilename(headerVal, fallback) {
    if (!headerVal) return fallback;
    const mUtf = /filename\*=UTF-8''([^;]+)/i.exec(headerVal);
    if (mUtf) {
      try { return decodeURIComponent(mUtf[1]); } catch (_) {}
    }
    const mPlain = /filename="?([^";]+)"?/i.exec(headerVal);
    return mPlain ? mPlain[1] : fallback;
  }

  function resetConfirmBtn(btn) {
    if (!btn) return;
    if (btn._confirmTimer) { clearTimeout(btn._confirmTimer); btn._confirmTimer = null; }
    if (btn.dataset.confirming === "1") {
      btn.dataset.confirming = "";
      btn.classList.remove("is-confirming");
      if (btn.dataset.origLabel) btn.textContent = btn.dataset.origLabel;
    }
  }

  function armInlineConfirm(btn, confirmLabel) {
    if (btn.dataset.confirming === "1") {
      resetConfirmBtn(btn);
      return true;
    }
    btn.dataset.origLabel = btn.textContent;
    btn.dataset.confirming = "1";
    btn.classList.add("is-confirming");
    btn.textContent = confirmLabel;
    btn._confirmTimer = setTimeout(() => resetConfirmBtn(btn), 3000);
    return false;
  }

  function updateToolbar() {
    const selBtn = $("#gal-select-all-btn");
    const dlSelBtn = $("#gal-batch-dl-btn");
    const delSelBtn = $("#gal-batch-del-btn");
    const clearBtn = $("#gal-clear-cat-btn");
    const total = currentItems.length;
    const count = selectedKeys.size;
    if (selBtn) {
      selBtn.disabled = total === 0;
      selBtn.textContent = total > 0 && count === total ? "取消全选" : "全选";
    }
    if (dlSelBtn) {
      dlSelBtn.disabled = count === 0 || isBatchDownloading;
      dlSelBtn.textContent = isBatchDownloading ? "打包下载中..." : `下载所选 (${count})`;
    }
    if (delSelBtn) {
      if (delSelBtn.dataset.confirming !== "1") delSelBtn.textContent = `删除所选 (${count})`;
      delSelBtn.disabled = count === 0;
      if (count === 0) resetConfirmBtn(delSelBtn);
    }
    if (clearBtn) {
      clearBtn.disabled = total === 0;
      if (total === 0) resetConfirmBtn(clearBtn);
      else if (clearBtn.dataset.confirming !== "1") {
        clearBtn.textContent = filterType === "images"
          ? "清空图像分类"
          : (filterType === "videos" ? "清空视频分类" : (filterType === "music" ? "清空音乐分类" : "清空当前分类"));
      }
    }
  }

  function renderPane() {
    const pane = $("#tab-gallery");
    if (!pane) return;
    pane.innerHTML = `
      <div class="stack" style="height:100%">
        <div class="card row gallery-toolbar">
          <div class="row" style="flex-wrap:wrap;gap:6px">
            <h3 style="margin:0">作品画廊</h3>
            <button type="button" class="btn btn-sm gal-filter${filterType === "" ? " btn-primary" : ""}" data-type="">全部</button>
            <button type="button" class="btn btn-sm gal-filter${filterType === "images" ? " btn-primary" : ""}" data-type="images">图像作品</button>
            <button type="button" class="btn btn-sm gal-filter${filterType === "videos" ? " btn-primary" : ""}" data-type="videos">音视频作品</button>
            <button type="button" class="btn btn-sm gal-filter${filterType === "music" ? " btn-primary" : ""}" data-type="music">音乐作品</button>
          </div>
          <div class="row" style="flex-wrap:wrap;gap:6px">
            <button type="button" id="gal-select-all-btn" class="btn btn-sm" disabled>全选</button>
            <button type="button" id="gal-batch-dl-btn" class="btn btn-sm btn-primary" disabled>下载所选 (0)</button>
            <button type="button" id="gal-batch-del-btn" class="btn btn-sm btn-danger" disabled>删除所选 (0)</button>
            <button type="button" id="gal-clear-cat-btn" class="btn btn-sm btn-danger" disabled>清空当前分类</button>
            <button type="button" id="gal-refresh-btn" class="btn btn-sm">刷新作品</button>
          </div>
        </div>
        <div id="gal-grid" class="gallery-grid scroll-y"></div>
      </div>`;

    $("#gal-refresh-btn").addEventListener("click", loadGallery);
    $("#gal-select-all-btn").addEventListener("click", toggleSelectAll);
    $("#gal-batch-dl-btn").addEventListener("click", handleBatchDownloadSelected);
    $("#gal-batch-del-btn").addEventListener("click", handleBatchDeleteSelected);
    $("#gal-clear-cat-btn").addEventListener("click", handleClearCategory);
    $("#tab-gallery").querySelectorAll(".gal-filter").forEach(btn => btn.addEventListener("click", () => {
      filterType = btn.dataset.type;
      selectedKeys.clear();
      resetConfirmBtn($("#gal-batch-del-btn"));
      resetConfirmBtn($("#gal-clear-cat-btn"));
      $("#tab-gallery").querySelectorAll(".gal-filter").forEach(b => b.classList.toggle("btn-primary", b === btn));
      loadGallery();
    }));

    if (!globalLifecycleBound) {
      globalLifecycleBound = true;
      document.addEventListener("visibilitychange", () => {
        if (document.hidden && activeHoverVideo) stopHoverVideo(activeHoverVideo);
      });
      window.addEventListener("blur", () => {
        if (activeHoverVideo && !isVideoProtected(activeHoverVideo)) stopHoverVideo(activeHoverVideo);
      });
    }
  }

  function toggleSelectAll() {
    if (!currentItems.length) return;
    const allSelected = selectedKeys.size === currentItems.length;
    selectedKeys.clear();
    if (!allSelected) currentItems.forEach(it => selectedKeys.add(itemKey(it.media_type, it.filename)));
    $("#gal-grid").querySelectorAll(".gallery-card").forEach(card => {
      const checked = selectedKeys.has(card.dataset.key);
      card.classList.toggle("is-selected", checked);
      const cb = card.querySelector(".gal-check");
      if (cb) cb.checked = checked;
    });
    updateToolbar();
  }

  async function handleBatchDownloadSelected() {
    if (isBatchDownloading || selectedKeys.size === 0) return;
    const itemMap = new Map(currentItems.map(it => [itemKey(it.media_type, it.filename), it]));
    const picked = [];
    for (const key of selectedKeys) {
      const it = itemMap.get(key);
      if (it) picked.push(it);
    }
    if (!picked.length) return;
    if (picked.length === 1) {
      const only = picked[0];
      triggerBrowserDownload(buildDownloadUrl(only.url), only.filename);
      toast(`开始下载 ${only.filename}`, "ok");
      return;
    }

    isBatchDownloading = true;
    updateToolbar();
    try {
      const items = picked.map(it => ({ media_type: it.media_type, filename: it.filename }));
      const resp = await apiFetch("/api/gallery/batch-download", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ items }),
      });
      if (!resp.ok) {
        const data = await resp.json().catch(() => ({}));
        throw new Error(data.error || `HTTP ${resp.status}`);
      }
      const blob = await resp.blob();
      const dlName = parseDispositionFilename(
        resp.headers.get("Content-Disposition"),
        `srvor_gallery_${items.length}items.zip`
      );
      const blobUrl = URL.createObjectURL(blob);
      triggerBrowserDownload(blobUrl, dlName);
      setTimeout(() => URL.revokeObjectURL(blobUrl), 60000);
      toast(`已打包下载 ${items.length} 件作品`, "ok");
    } catch (err) {
      toast("批量下载失败：" + err.message, "err");
    } finally {
      isBatchDownloading = false;
      updateToolbar();
    }
  }

  async function handleBatchDeleteSelected() {
    const btn = $("#gal-batch-del-btn");
    const count = selectedKeys.size;
    if (count === 0) return;
    if (!armInlineConfirm(btn, `确认删除所选 (${count})?`)) return;
    const items = [];
    for (const key of selectedKeys) {
      const idx = key.indexOf("/");
      if (idx > 0) items.push({ media_type: key.slice(0, idx), filename: key.slice(idx + 1) });
    }
    btn.disabled = true;
    try {
      const resp = await apiFetch("/api/gallery/batch-delete", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ items }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      selectedKeys.clear();
      const failN = Array.isArray(data.failed) ? data.failed.length : 0;
      toast(failN > 0 ? `已删除 ${data.deleted || 0} 项，${failN} 项失败` : `已批量删除 ${data.deleted || 0} 件作品`, failN > 0 ? "err" : "ok");
      await loadGallery();
    } catch (err) {
      toast("批量删除失败：" + err.message, "err");
      updateToolbar();
    }
  }

  async function handleClearCategory() {
    const btn = $("#gal-clear-cat-btn");
    if (!currentItems.length) return;
    const label = filterType === "images"
      ? "全部图像"
      : (filterType === "videos" ? "全部音视频" : (filterType === "music" ? "全部音乐" : "全部画廊作品"));
    if (!armInlineConfirm(btn, `确认清空${label}?`)) return;
    btn.disabled = true;
    try {
      const resp = await apiFetch("/api/gallery/batch-delete", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ clear_type: filterType || "all" }),
      });
      const data = await resp.json().catch(() => ({}));
      if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
      selectedKeys.clear();
      toast(`已清空 ${data.deleted || 0} 件作品`, "ok");
      await loadGallery();
    } catch (err) {
      toast("清空分类失败：" + err.message, "err");
      updateToolbar();
    }
  }

  async function loadGallery() {
    try {
      const q = filterType ? `?type=${encodeURIComponent(filterType)}&kind=${encodeURIComponent(filterType)}` : "";
      const resp = await apiFetch(`/api/gallery${q}`);
      if (!resp.ok) {
        const data = await resp.json().catch(() => ({}));
        throw new Error(data.error || `HTTP ${resp.status}`);
      }
      const { items = [] } = await resp.json();
      currentItems = items;
      const valid = new Set(items.map(it => itemKey(it.media_type, it.filename)));
      for (const k of [...selectedKeys]) {
        if (!valid.has(k)) selectedKeys.delete(k);
      }
      renderItems(items);
      updateToolbar();
    } catch (err) { toast("加载画廊失败: " + err.message, "err"); }
  }

  function isVideoProtected(video) {
    return document.fullscreenElement === video
      || document.webkitFullscreenElement === video
      || Boolean(video.webkitDisplayingFullscreen)
      || document.pictureInPictureElement === video;
  }

  function clearHoverTimer(video) {
    const timer = hoverTimers.get(video);
    if (timer) {
      clearTimeout(timer);
      hoverTimers.delete(video);
    }
  }

  function setAutoMutedHint(video, show) {
    const hint = video.closest(".gallery-media-wrap")?.querySelector(".gallery-mute-hint");
    if (hint) hint.classList.toggle("hidden", !show);
  }

  function pauseOtherVideos(exceptVideo) {
    const grid = $("#gal-grid");
    if (!grid) return;
    grid.querySelectorAll("video.gallery-media").forEach(v => {
      if (v === exceptVideo || isVideoProtected(v)) return;
      clearHoverTimer(v);
      hoverTokens.set(v, (hoverTokens.get(v) || 0) + 1);
      v.dataset.hovering = "0";
      try { v.pause(); } catch (_) {}
      if (v.dataset.autoMuted === "1") {
        v.muted = false;
        delete v.dataset.autoMuted;
        setAutoMutedHint(v, false);
      }
    });
  }

  function stopHoverVideo(video) {
    clearHoverTimer(video);
    hoverTokens.set(video, (hoverTokens.get(video) || 0) + 1);
    video.dataset.hovering = "0";
    if (activeHoverVideo === video) activeHoverVideo = null;
    if (isVideoProtected(video)) return;
    try { video.pause(); } catch (_) {}
    if (video.dataset.autoMuted === "1") {
      video.muted = false;
      delete video.dataset.autoMuted;
      setAutoMutedHint(video, false);
    }
  }

  function playGalleryVideo(video) {
    const token = (hoverTokens.get(video) || 0) + 1;
    hoverTokens.set(video, token);
    pauseOtherVideos(video);
    if (video.ended || (Number.isFinite(video.duration) && video.duration > 0 && video.currentTime >= video.duration - 0.1)) {
      try { video.currentTime = 0; } catch (_) {}
    }
    if (!video.paused && !video.ended) {
      activeHoverVideo = video;
      return;
    }
    activeHoverVideo = video;
    const p = video.play();
    if (p && typeof p.then === "function") {
      p.then(() => {
        if ((hoverTokens.get(video) || 0) !== token || video.dataset.hovering !== "1") {
          if (!isVideoProtected(video)) { try { video.pause(); } catch (_) {} }
        }
      }).catch(err => {
        if ((hoverTokens.get(video) || 0) !== token || video.dataset.hovering !== "1") return;
        if (err && err.name === "NotAllowedError" && !video.muted) {
          video.muted = true;
          video.dataset.autoMuted = "1";
          setAutoMutedHint(video, true);
          const retry = video.play();
          if (retry && typeof retry.then === "function") {
            retry.then(() => {
              if ((hoverTokens.get(video) || 0) !== token || video.dataset.hovering !== "1") {
                if (!isVideoProtected(video)) { try { video.pause(); } catch (_) {} }
              }
            }).catch(() => {});
          }
        }
      });
    }
  }

  function startHoverVideo(video) {
    video.dataset.hovering = "1";
    clearHoverTimer(video);
    const timer = setTimeout(() => {
      hoverTimers.delete(video);
      if (video.dataset.hovering !== "1" || !video.isConnected || document.hidden) return;
      playGalleryVideo(video);
    }, HOVER_PLAY_DELAY_MS);
    hoverTimers.set(video, timer);
  }

  function mountGalleryVideo(card, autoplay) {
    const existing = card.querySelector("video.gallery-media");
    if (existing) {
      if (autoplay) {
        existing.dataset.hovering = "1";
        playGalleryVideo(existing);
      }
      return existing;
    }
    const stage = card.querySelector(".gallery-video-stage");
    if (!stage) return null;
    const videoSrc = stage.dataset.videoSrc || "";
    const posterSrc = stage.dataset.posterSrc || "";
    if (!videoSrc) return null;

    const video = document.createElement("video");
    video.className = "gallery-media";
    video.controls = true;
    video.loop = true;
    video.playsInline = true;
    video.preload = "auto";
    if (posterSrc) video.poster = posterSrc;
    video.src = videoSrc;
    video.addEventListener("play", () => pauseOtherVideos(video));
    video.addEventListener("volumechange", () => {
      if (!video.muted) {
        delete video.dataset.autoMuted;
        setAutoMutedHint(video, false);
      }
    });
    stage.replaceWith(video);
    if (autoplay) {
      video.dataset.hovering = "1";
      playGalleryVideo(video);
    }
    return video;
  }

  function bindVideoHoverPlayback(grid) {
    grid.querySelectorAll(".gallery-card").forEach(card => {
      const stage = card.querySelector(".gallery-video-stage");
      const initVideo = card.querySelector("video.gallery-media");
      if (!stage && !initVideo) return;

      const poster = card.querySelector(".gallery-video-poster");
      const fallback = card.querySelector(".gallery-video-fallback");
      if (poster && fallback) {
        poster.addEventListener("error", () => {
          poster.classList.add("hidden");
          fallback.classList.remove("hidden");
        }, { once: true });
      }
      if (stage) {
        stage.addEventListener("click", () => mountGalleryVideo(card, true));
      }

      card.addEventListener("mouseenter", () => {
        card.dataset.hovering = "1";
        const video = card.querySelector("video.gallery-media");
        if (video) {
          startHoverVideo(video);
          return;
        }
        const prevT = stageHoverTimers.get(card);
        if (prevT) clearTimeout(prevT);
        const timer = setTimeout(() => {
          stageHoverTimers.delete(card);
          if (card.dataset.hovering !== "1" || !card.isConnected || document.hidden) return;
          mountGalleryVideo(card, true);
        }, HOVER_PLAY_DELAY_MS);
        stageHoverTimers.set(card, timer);
      });

      card.addEventListener("mouseleave", () => {
        card.dataset.hovering = "0";
        const prevT = stageHoverTimers.get(card);
        if (prevT) { clearTimeout(prevT); stageHoverTimers.delete(card); }
        const video = card.querySelector("video.gallery-media");
        if (video) stopHoverVideo(video);
      });

      const hint = card.querySelector(".gallery-mute-hint");
      if (hint) {
        hint.addEventListener("click", e => {
          e.stopPropagation();
          const v = card.querySelector("video.gallery-media");
          if (!v) return;
          v.muted = false;
          delete v.dataset.autoMuted;
          setAutoMutedHint(v, false);
          if (v.paused) v.play().catch(() => {});
        });
      }
    });
  }

  function bindImageHoverUpgrade(grid) {
    grid.querySelectorAll(".gallery-card").forEach(card => {
      const img = card.querySelector("img.gal-zoom[data-full-src]");
      if (!img) return;
      const badge = card.querySelector(".gallery-hd-badge");
      card.addEventListener("mouseenter", () => {
        if (img.dataset.loadedFull === "1") return;
        const fullSrc = img.dataset.fullSrc;
        if (!fullSrc) return;
        const prev = imageHoverTimers.get(img);
        if (prev) clearTimeout(prev);
        const timer = setTimeout(() => {
          imageHoverTimers.delete(img);
          if (!img.isConnected || img.dataset.loadedFull === "1") return;
          const token = (imageHoverTokens.get(img) || 0) + 1;
          imageHoverTokens.set(img, token);
          if (badge) badge.textContent = "加载原图…";
          const loader = new Image();
          loader.onload = () => {
            if (!img.isConnected || (imageHoverTokens.get(img) || 0) !== token) return;
            img.src = fullSrc;
            img.dataset.loadedFull = "1";
            if (badge) { badge.textContent = "HD 原图"; badge.classList.add("is-hd"); }
          };
          loader.onerror = () => {
            if ((imageHoverTokens.get(img) || 0) !== token) return;
            if (badge) badge.textContent = "缩略图";
          };
          loader.src = fullSrc;
        }, HOVER_IMAGE_DELAY_MS);
        imageHoverTimers.set(img, timer);
      });
      card.addEventListener("mouseleave", () => {
        const prev = imageHoverTimers.get(img);
        if (prev) { clearTimeout(prev); imageHoverTimers.delete(img); }
        imageHoverTokens.set(img, (imageHoverTokens.get(img) || 0) + 1);
        if (badge && img.dataset.loadedFull !== "1") badge.textContent = "缩略图";
      });
    });
  }

  function pauseAllGalleryVideos() {
    const grid = $("#gal-grid");
    if (!grid) return;
    grid.querySelectorAll("video.gallery-media").forEach(v => stopHoverVideo(v));
    grid.querySelectorAll("audio.gallery-audio").forEach(a => { try { a.pause(); } catch (_) {} });
  }

  function bindAudioPlayback(grid) {
    grid.querySelectorAll("audio.gallery-audio").forEach(aud => {
      aud.addEventListener("play", () => {
        grid.querySelectorAll("audio.gallery-audio").forEach(o => { if (o !== aud) { try { o.pause(); } catch (_) {} } });
        pauseOtherVideos(null);
      });
    });
  }

  function buildMusicDetailsHTML(it, key) {
    const abc = it.params?.abc || it.abc || "";
    const lyrics = it.params?.lyrics || it.lyrics || "";
    const parts = [];
    if (lyrics) {
      parts.push(`<details class="gallery-music-details"><summary>查看歌词摘要</summary><pre class="gallery-music-code">${esc(lyrics)}</pre></details>`);
    }
    if (abc) {
      parts.push(`<details class="gallery-music-details"><summary>查看 ABC 乐谱</summary>
        <div class="row" style="margin-top:6px"><button type="button" class="btn btn-sm gal-copy-abc" data-key="${esc(key)}">复制 ABC 乐谱</button></div>
        <pre class="gallery-music-code">${esc(abc)}</pre></details>`);
    }
    return parts.join("");
  }

  function renderItems(items) {
    pauseAllGalleryVideos();
    const grid = $("#gal-grid");
    if (!items.length) {
      grid.innerHTML = `<div class="card" style="color:var(--text-muted)">暂无已落盘的生成作品。图像、音视频和音乐作品生成完成后将自动保存至 /mnt/data/srvor/outputs/ 并在此展示。</div>`;
      return;
    }
    const itemMap = new Map(items.map(it => [itemKey(it.media_type, it.filename), it]));
    grid.innerHTML = items.map(it => {
      const key = itemKey(it.media_type, it.filename);
      const checked = selectedKeys.has(key);
      const isVideo = it.media_type === "videos";
      const isMusic = isMusicItem(it);
      const dlUrl = buildDownloadUrl(it.url);
      const subLangs = Array.isArray(it.params?.subtitle_langs) ? it.params.subtitle_langs : [];
      const subBadge = (isVideo && it.params?.subtitle_status === "burned")
        ? `<span class="subtitle-badge">${subLangs.includes("zh") && subLangs.includes("en") ? "硬字幕·中英" : (subLangs.includes("en") ? "硬字幕·英" : "硬字幕·中")}</span>`
        : "";
      const durText = (isMusic || isVideo) ? formatAudioDuration(it.params?.duration_s ?? it.duration_s) : "";
      const fmtText = isMusic ? String(it.params?.format || (it.filename || "").split(".").pop() || "flac").toUpperCase() : "";
      const thumbUrl = it.thumb_url || ((isVideo || !isMusic) ? `${it.url}${it.url.includes("?") ? "&" : "?"}thumb=1` : "");
      const typeCls = isVideo ? "is-video" : (isMusic ? "is-music" : "is-image");
      const typeIcon = isVideo ? ICON_VIDEO : (isMusic ? ICON_MUSIC : ICON_IMAGE);
      const typeLabel = isVideo ? "视频" : (isMusic ? "音乐" : "图片");
      const typeBadge = `<span class="gallery-type-badge ${typeCls}" title="${typeLabel}作品">${typeIcon}<span>${typeLabel}</span></span>`;
      const media = isVideo
        ? `<div class="gallery-video-stage" data-video-src="${esc(it.url)}" data-poster-src="${esc(thumbUrl)}" title="鼠标悬停或点击加载视频">
            <img class="gallery-media gallery-video-poster" src="${esc(thumbUrl)}" alt="${esc(it.filename)}" loading="lazy" decoding="async" />
            <div class="gallery-video-fallback hidden">
              <div style="font-size:26px;opacity:0.85">🎬</div>
              <strong>${esc(it.model || "视频作品")}</strong>
              <span style="opacity:0.8">${esc(formatBytes(it.size_bytes))}${durText ? ` · ${esc(durText)}` : ""}</span>
            </div>
            <span class="gallery-hover-pill">▶ 悬停加载视频</span>
          </div>`
        : (isMusic
          ? `<div class="gallery-music-stage">
              <div class="gallery-music-head">
                <strong>${esc(it.params?.title || it.model || "YuE2-3B 音乐")}</strong>
                <span class="gallery-music-meta">${fmtText ? `<span>${esc(fmtText)}</span>` : ""}${durText ? `<span>· ${esc(durText)}</span>` : ""}</span>
              </div>
              <audio class="gallery-audio" controls preload="none" src="${esc(it.url)}"></audio>
            </div>`
          : `<img class="gallery-media gal-zoom" data-key="${esc(key)}" data-full-src="${esc(it.url)}" data-loaded-full="0" src="${esc(thumbUrl)}" alt="${esc(it.filename)}" loading="lazy" decoding="async" /><span class="gallery-hd-badge" title="鼠标悬停按需加载高清原图">缩略图</span>`);
      const muteHint = isVideo
        ? `<button type="button" class="gallery-mute-hint hidden" title="浏览器限制未交互前自动有声播放，点击恢复声音">静音预览 · 点此开声</button>`
        : "";
      const styleOrPrompt = isMusic ? (it.params?.style || it.style || it.prompt || it.filename) : (it.prompt || it.filename);
      const musicDetails = isMusic ? buildMusicDetailsHTML(it, key) : "";
      return `<div class="gallery-card${checked ? " is-selected" : ""}" data-key="${esc(key)}">
        <div class="gallery-media-wrap">
          <label class="gallery-select" title="勾选以批量下载或删除"><input type="checkbox" class="gal-check" data-key="${esc(key)}" ${checked ? "checked" : ""} /></label>
          ${typeBadge}
          <a class="gallery-quick-dl" href="${esc(dlUrl)}" download="${esc(it.filename)}" title="下载原文件">${ICON_DOWNLOAD}<span>下载</span></a>
          ${muteHint}
          ${media}
        </div>
        <div class="gallery-info">
          <div class="row" style="justify-content:space-between">
            <div class="row" style="gap:6px"><strong>${esc(it.model || it.media_type)}</strong>${subBadge}${durText ? `<span class="subtitle-badge">${esc(durText)}</span>` : ""}</div>
            <span style="color:var(--text-muted)">${formatBytes(it.size_bytes)}</span>
          </div>
          <div class="gallery-prompt" title="${esc(styleOrPrompt)}">${esc(styleOrPrompt)}</div>
          ${musicDetails}
          <div style="color:var(--text-muted);font-size:11px">${esc((it.created_at || "").replace("T", " ").slice(0, 19))}</div>
          <div class="row" style="margin-top:4px;flex-wrap:wrap">
            <a class="btn btn-sm btn-primary" href="${esc(dlUrl)}" download="${esc(it.filename)}">${ICON_DOWNLOAD}<span>下载</span></a>
            <button type="button" class="btn btn-sm btn-danger gal-del" data-type="${esc(it.media_type)}" data-name="${esc(it.filename)}">删除</button>
          </div>
        </div>
      </div>`;
    }).join("");

    grid.querySelectorAll(".gal-zoom").forEach(img => img.addEventListener("click", () => {
      const it = itemMap.get(img.dataset.key);
      if (!it) {
        openLightbox(`<img src="${img.src}" />`);
        return;
      }
      openLightbox(`<img src="${esc(it.url)}" alt="${esc(it.filename)}" />`, {
        downloadUrl: buildDownloadUrl(it.url),
        filename: it.filename,
        title: `${it.model || "图片作品"} · ${formatBytes(it.size_bytes)} · ${it.filename}`,
      });
    }));
    grid.querySelectorAll(".gal-check").forEach(cb => cb.addEventListener("change", () => {
      const key = cb.dataset.key;
      if (cb.checked) selectedKeys.add(key); else selectedKeys.delete(key);
      const card = cb.closest(".gallery-card");
      if (card) card.classList.toggle("is-selected", cb.checked);
      updateToolbar();
    }));
    grid.querySelectorAll(".gal-del").forEach(btn => btn.addEventListener("click", async () => {
      if (!armInlineConfirm(btn, "确认删除?")) return;
      btn.disabled = true;
      try {
        const resp = await apiFetch(`/api/gallery/${encodeURIComponent(btn.dataset.type)}/${encodeURIComponent(btn.dataset.name)}`, { method: "DELETE" });
        const data = await resp.json().catch(() => ({}));
        if (!resp.ok) throw new Error(data.error || `HTTP ${resp.status}`);
        selectedKeys.delete(itemKey(btn.dataset.type, btn.dataset.name));
        toast("已删除作品", "ok");
        await loadGallery();
      } catch (err) {
        btn.disabled = false;
        toast("删除失败：" + err.message, "err");
      }
    }));

    grid.querySelectorAll(".gal-copy-abc").forEach(btn => btn.addEventListener("click", () => {
      const it = itemMap.get(btn.dataset.key);
      const abc = it && (it.params?.abc || it.abc);
      if (abc) copyGalleryText(abc, " ABC 乐谱");
    }));

    bindVideoHoverPlayback(grid);
    bindImageHoverUpgrade(grid);
    bindAudioPlayback(grid);
  }

  document.addEventListener("DOMContentLoaded", renderPane);
  document.addEventListener("srvor:ready", loadGallery);
  document.addEventListener("srvor:tab", e => { if (e.detail === "gallery") loadGallery(); });
})();
