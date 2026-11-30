(() => {
  const { $, esc, toast, formatBytes, apiFetch, openLightbox } = window.SRVOR;
  let filterType = "";
  let currentItems = [];
  let isBatchDownloading = false;
  const selectedKeys = new Set();

  const ICON_IMAGE = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="3" width="18" height="18" rx="2"/><circle cx="8.5" cy="8.5" r="1.5"/><polyline points="21 15 16 10 5 21"/></svg>`;
  const ICON_VIDEO = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><polygon points="23 7 16 12 23 17 23 7"/><rect x="1" y="5" width="15" height="14" rx="2"/></svg>`;
  const ICON_DOWNLOAD = `<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"/><polyline points="7 10 12 15 17 10"/><line x1="12" y1="15" x2="12" y2="3"/></svg>`;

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
        clearBtn.textContent = filterType === "images" ? "清空图像分类" : (filterType === "videos" ? "清空视频分类" : "清空当前分类");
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
            <button type="button" class="btn btn-sm gal-filter btn-primary" data-type="">全部</button>
            <button type="button" class="btn btn-sm gal-filter" data-type="images">图像作品</button>
            <button type="button" class="btn btn-sm gal-filter" data-type="videos">音视频作品</button>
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
    const label = filterType === "images" ? "全部图像" : (filterType === "videos" ? "全部音视频" : "全部画廊作品");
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
      const q = filterType ? `?type=${encodeURIComponent(filterType)}` : "";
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

  function renderItems(items) {
    const grid = $("#gal-grid");
    if (!items.length) {
      grid.innerHTML = `<div class="card" style="color:var(--text-muted)">暂无已落盘的生成作品。图像和音视频生成完成后将自动保存至 /mnt/data/srvor/outputs/ 并在此展示。</div>`;
      return;
    }
    const itemMap = new Map(items.map(it => [itemKey(it.media_type, it.filename), it]));
    grid.innerHTML = items.map(it => {
      const key = itemKey(it.media_type, it.filename);
      const checked = selectedKeys.has(key);
      const isVideo = it.media_type === "videos";
      const dlUrl = buildDownloadUrl(it.url);
      const subLangs = Array.isArray(it.params?.subtitle_langs) ? it.params.subtitle_langs : [];
      const subBadge = (isVideo && it.params?.subtitle_status === "burned")
        ? `<span class="subtitle-badge">${subLangs.includes("zh") && subLangs.includes("en") ? "硬字幕·中英" : (subLangs.includes("en") ? "硬字幕·英" : "硬字幕·中")}</span>`
        : "";
      const typeBadge = `<span class="gallery-type-badge ${isVideo ? "is-video" : "is-image"}" title="${isVideo ? "视频作品" : "图片作品"}">${isVideo ? ICON_VIDEO : ICON_IMAGE}<span>${isVideo ? "视频" : "图片"}</span></span>`;
      const media = isVideo
        ? `<video class="gallery-media" controls playsinline preload="metadata" src="${esc(it.url)}"></video>`
        : `<img class="gallery-media gal-zoom" data-key="${esc(key)}" src="${esc(it.url)}" alt="${esc(it.filename)}" loading="lazy" />`;
      return `<div class="gallery-card${checked ? " is-selected" : ""}" data-key="${esc(key)}">
        <div class="gallery-media-wrap">
          <label class="gallery-select" title="勾选以批量下载或删除"><input type="checkbox" class="gal-check" data-key="${esc(key)}" ${checked ? "checked" : ""} /></label>
          ${typeBadge}
          <a class="gallery-quick-dl" href="${esc(dlUrl)}" download="${esc(it.filename)}" title="下载原文件">${ICON_DOWNLOAD}<span>下载</span></a>
          ${media}
        </div>
        <div class="gallery-info">
          <div class="row" style="justify-content:space-between">
            <div class="row" style="gap:6px"><strong>${esc(it.model || it.media_type)}</strong>${subBadge}</div>
            <span style="color:var(--text-muted)">${formatBytes(it.size_bytes)}</span>
          </div>
          <div class="gallery-prompt" title="${esc(it.prompt || it.filename)}">${esc(it.prompt || it.filename)}</div>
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
  }

  document.addEventListener("DOMContentLoaded", renderPane);
  document.addEventListener("srvor:ready", loadGallery);
  document.addEventListener("srvor:tab", e => { if (e.detail === "gallery") loadGallery(); });
})();
