/* srvor-studio 全局应用外壳、认证、项目管理与跨模块协同框架 */
(() => {
  const state = {
    user: null,
    projects: [],
    currentProject: null,
    currentStep: 1,
    activeTasks: {},
  };

  function $(sel, root = document) { return root.querySelector(sel); }
  function $$(sel, root = document) { return Array.from(root.querySelectorAll(sel)); }

  function esc(str) {
    return String(str ?? "").replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  function fmtSec(sec) {
    const num = Number(sec || 0);
    if (!Number.isFinite(num) || num <= 0) return "0.0s";
    if (num < 60) return `${num.toFixed(1)}s`;
    const m = Math.floor(num / 60);
    const s = Math.floor(num % 60);
    return `${m}分${String(s).padStart(2, "0")}秒`;
  }

  function mediaUrl(url, bust = false) {
    if (!url) return "";
    const normalized = url.startsWith("/") || url.startsWith("http") || url.startsWith("blob:")
      ? url : `/${url}`;
    if (!bust) return normalized;
    const sep = normalized.includes("?") ? "&" : "?";
    return `${normalized}${sep}_t=${Date.now()}`;
  }

  function toast(msg, type = "info") {
    const box = $("#toast-container");
    if (!box) return;
    const el = document.createElement("div");
    el.className = `toast toast-${type}`;
    el.textContent = msg;
    box.appendChild(el);
    setTimeout(() => {
      el.classList.add("toast-out");
      setTimeout(() => el.remove(), 260);
    }, 4200);
  }

  function showAuthOverlay(msg = "") {
    $("#auth-overlay")?.classList.remove("hidden");
    $("#app-shell")?.classList.add("hidden");
    const errEl = $("#login-error");
    if (errEl) {
      if (msg) {
        errEl.textContent = msg;
        errEl.classList.remove("hidden");
      } else {
        errEl.classList.add("hidden");
      }
    }
  }

  function hideAuthOverlay() {
    $("#auth-overlay")?.classList.add("hidden");
    $("#app-shell")?.classList.remove("hidden");
    $("#login-error")?.classList.add("hidden");
  }

  async function api(path, options = {}) {
    const opts = { credentials: "same-origin", ...options };
    const headers = new Headers(opts.headers || {});
    const isPlainObj = opts.body && typeof opts.body === "object"
      && !(opts.body instanceof FormData) && !(opts.body instanceof Blob)
      && !(opts.body instanceof URLSearchParams);
    if (isPlainObj) {
      opts.body = JSON.stringify(opts.body);
      if (!headers.has("Content-Type")) headers.set("Content-Type", "application/json");
    }
    opts.headers = headers;

    const resp = await fetch(path, opts);
    if (resp.status === 401) {
      state.user = null;
      showAuthOverlay("登录会话已失效，请重新登录");
      throw new Error("未登录或会话已过期，请先登录");
    }

    const ct = resp.headers.get("Content-Type") || "";
    const text = await resp.text();
    let data = null;
    if (ct.includes("application/json") || (text && (text.startsWith("{") || text.startsWith("[")))) {
      try { data = JSON.parse(text); } catch (_) { data = null; }
    }
    if (!resp.ok) {
      const msg = (data && (data.error || data.message)) || text || `请求失败（HTTP ${resp.status}）`;
      throw new Error(msg);
    }
    return data ?? text;
  }

  function formatDurationCN(sec) {
    const num = Math.max(0, Math.round(Number(sec) || 0));
    if (num <= 0) return "0秒";
    const h = Math.floor(num / 3600);
    const m = Math.floor((num % 3600) / 60);
    const s = num % 60;
    if (h > 0) return `${h}小时${m}分${s}秒`;
    if (m > 0) return s > 0 ? `${m}分${s}秒` : `${m}分`;
    return `${s}秒`;
  }

  function renderTaskProgressLines(task) {
    const t = task || {};
    const st = String(t.status || "").toLowerCase();
    const pct = Math.max(0, Math.min(100, Number(t.progress || 0)));
    const stage = t.stage_label || t.detail || t.kind || (st === "queued" ? "排队等待中" : "任务执行中");
    const sub = t.progress_detail || (t.detail && t.detail !== stage ? t.detail : "");
    const qPrefix = st === "queued" && Number(t.queue_position) > 0 ? `排队第 ${t.queue_position} 位 · ` : "";
    const left = `${qPrefix}${stage}${sub ? ` · ${sub}` : ""}`;

    const stageEta = Number(t.stage_eta_seconds || 0);
    const totalEta = Number(t.eta_seconds || 0);
    const estTotal = Number(t.estimated_total_seconds || 0);
    const elapsed = Number(t.elapsed_seconds || 0);

    const parts = [];
    if (stageEta > 0 && totalEta > 0 && Math.abs(stageEta - totalEta) >= 5) {
      parts.push(`本阶段还需 ${formatDurationCN(stageEta)}`);
      parts.push(`任务总剩 ${formatDurationCN(totalEta)}`);
    } else if (totalEta > 0) {
      parts.push(`预计还需 ${formatDurationCN(totalEta)}`);
    } else if (stageEta > 0) {
      parts.push(`本阶段还需 ${formatDurationCN(stageEta)}`);
    }

    if (estTotal > 0) {
      const elPart = elapsed > 0 ? `（已耗时 ${formatDurationCN(elapsed)}）` : "";
      parts.push(`预计总耗时 ${formatDurationCN(estTotal)}${elPart}`);
    } else if (elapsed > 0) {
      parts.push(`已耗时 ${formatDurationCN(elapsed)}`);
    }
    parts.push(`${Math.round(pct)}%`);

    return { left, right: parts.join(" · "), pct };
  }

  function summarizeBatchTasks(tasksById, startAtMs, prefix) {
    const list = Object.values(tasksById || {});
    const total = list.length || 1;
    let doneCount = 0;
    let pctSum = 0;
    let active = null;
    let maxEta = 0;
    let maxEst = 0;

    for (const t of list) {
      const st = String(t.status || "").toLowerCase();
      const finished = st === "succeeded" || st === "completed" || st === "done";
      const failed = st === "failed" || st === "error" || st === "canceled" || st === "cancelled";
      if (finished || failed) {
        doneCount++;
        pctSum += 100;
      } else {
        pctSum += Number(t.progress || 0);
        maxEta = Math.max(maxEta, Number(t.eta_seconds || 0));
        maxEst = Math.max(maxEst, Number(t.estimated_total_seconds || 0));
        if (st === "running" && !active) active = t;
      }
    }
    if (!active) {
      active = list.find((t) => String(t.status || "").toLowerCase() === "queued") || list[list.length - 1];
    }

    const elapsed = Math.max(0, (Date.now() - startAtMs) / 1000);
    const currentIdx = Math.min(total, doneCount + 1);
    const pct = Math.min(99, pctSum / total);
    const stageText = active ? (active.stage_label || active.detail || "排队中") : "处理中";
    const left = `${prefix}第 ${currentIdx}/${total} 个节点 · ${stageText}${active?.progress_detail ? ` (${active.progress_detail})` : ""}`;

    const stageEta = Number(active?.stage_eta_seconds || 0);
    const estTotal = Math.max(maxEst, maxEta > 0 ? elapsed + maxEta : 0);
    const rightParts = [];
    if (stageEta > 0) rightParts.push(`当前阶段还需 ${formatDurationCN(stageEta)}`);
    if (maxEta > 0) rightParts.push(`批量总剩余 ${formatDurationCN(maxEta)}`);
    if (estTotal > 0) rightParts.push(`预计总耗时 ${formatDurationCN(estTotal)}（已耗时 ${formatDurationCN(elapsed)}）`);
    else rightParts.push(`已耗时 ${formatDurationCN(elapsed)}`);
    rightParts.push(`${Math.round(pct)}%`);

    return { left, right: rightParts.join(" · "), pct };
  }

  function updateTaskBadge() {
    const badge = $("#global-task-badge");
    const label = $("#global-task-text");
    if (!badge || !label) return;
    const entries = Object.values(state.activeTasks);
    if (entries.length === 0) {
      badge.classList.add("hidden");
      return;
    }
    badge.classList.remove("hidden");

    const running = entries.find((e) => String(e.task?.status || "").toLowerCase() === "running");
    const sortedQueued = entries
      .filter((e) => String(e.task?.status || "").toLowerCase() === "queued")
      .sort((a, b) => (Number(a.task?.queue_position) || 999) - (Number(b.task?.queue_position) || 999));
    const primary = running || sortedQueued[0] || entries[0];
    const pt = primary.task || {};
    const stage = pt.stage_label || primary.label || "后台任务";
    const stageEta = Number(pt.stage_eta_seconds || 0);

    if (entries.length === 1) {
      const totalEta = Number(pt.eta_seconds || 0);
      const etaTxt = stageEta > 0
        ? ` · 还需 ${formatDurationCN(stageEta)}`
        : (totalEta > 0 ? ` · 还需 ${formatDurationCN(totalEta)}` : "");
      label.textContent = `${stage}${etaTxt} · ${Math.round(primary.progress || 0)}%`;
      return;
    }

    const avgPct = entries.reduce((s, e) => s + Number(e.progress || 0), 0) / entries.length;
    const maxEta = Math.max(...entries.map((e) => Number(e.task?.eta_seconds || 0)));
    const maxEst = Math.max(...entries.map((e) => Number(e.task?.estimated_total_seconds || 0)));
    const parts = [`${entries.length}项任务 · ${stage}`];
    if (stageEta > 0) parts.push(`本阶段还需 ${formatDurationCN(stageEta)}`);
    if (maxEta > 0) parts.push(`队列总剩 ${formatDurationCN(maxEta)}`);
    if (maxEst > 0) parts.push(`总预计 ${formatDurationCN(maxEst)}`);
    parts.push(`${Math.round(avgPct)}%`);
    label.textContent = parts.join(" · ");
  }

  async function pollTask(taskId, onUpdate, intervalMs = 1000) {
    if (!taskId) throw new Error("任务编号为空");
    let maxPct = 0;
    state.activeTasks[taskId] = { id: taskId, label: "任务排队中", progress: 0, task: { status: "queued", progress: 0 } };
    updateTaskBadge();
    try {
      while (true) {
        const task = await api(`/api/tasks/${encodeURIComponent(taskId)}`);
        const st = String(task.status || "").toLowerCase();
        const finished = st === "succeeded" || st === "completed" || st === "done";
        const rawPct = Number(task.progress || 0);
        maxPct = finished ? 100 : Math.max(maxPct, Math.min(99, rawPct));
        const safeTask = { ...task, progress: maxPct };

        state.activeTasks[taskId] = {
          id: taskId,
          label: safeTask.stage_label || safeTask.detail || safeTask.kind || "任务执行中",
          progress: maxPct,
          task: safeTask,
        };
        updateTaskBadge();
        if (typeof onUpdate === "function") onUpdate(safeTask);

        if (finished) return safeTask;
        if (st === "failed" || st === "error" || st === "canceled" || st === "cancelled") {
          throw new Error(safeTask.error || safeTask.detail || "任务执行失败");
        }
        await new Promise((r) => setTimeout(r, intervalMs));
      }
    } finally {
      delete state.activeTasks[taskId];
      updateTaskBadge();
    }
  }

  function openModal({ title = "", bodyHTML = "", footerHTML = "", onMount } = {}) {
    const backdrop = $("#modal-backdrop");
    const titleEl = $("#modal-title");
    const bodyEl = $("#modal-body");
    const footerEl = $("#modal-footer");
    if (!backdrop || !titleEl || !bodyEl || !footerEl) return;
    titleEl.textContent = title;
    bodyEl.innerHTML = bodyHTML;
    footerEl.innerHTML = footerHTML;
    backdrop.classList.remove("hidden");
    if (typeof onMount === "function") onMount({ backdrop, bodyEl, footerEl });
  }

  function closeModal() {
    $("#modal-backdrop")?.classList.add("hidden");
    const bodyEl = $("#modal-body");
    const footerEl = $("#modal-footer");
    if (bodyEl) bodyEl.innerHTML = "";
    if (footerEl) footerEl.innerHTML = "";
  }

  function openLightbox(url, title = "预览", isVideo = false) {
    const backdrop = $("#lightbox-backdrop");
    const titleEl = $("#lightbox-title");
    const contentEl = $("#lightbox-content");
    if (!backdrop || !contentEl) return;
    if (titleEl) titleEl.textContent = title || "预览";
    const safeUrl = esc(mediaUrl(url));
    contentEl.innerHTML = isVideo
      ? `<video src="${safeUrl}" controls autoplay class="lightbox-media"></video>`
      : `<img src="${safeUrl}" alt="${esc(title)}" class="lightbox-media" />`;
    backdrop.classList.remove("hidden");
  }

  function closeLightbox() {
    $("#lightbox-backdrop")?.classList.add("hidden");
    const contentEl = $("#lightbox-content");
    if (contentEl) contentEl.innerHTML = "";
  }

  function renderProjectSelector() {
    const sel = $("#project-select");
    const emptyEl = $("#empty-project-state");
    const hasProjects = state.projects.length > 0;
    const renameBtn = $("#btn-rename-project");
    const delBtn = $("#btn-delete-project");

    if (renameBtn) renameBtn.disabled = !state.currentProject;
    if (delBtn) delBtn.disabled = !state.currentProject;

    if (sel) {
      if (!hasProjects) {
        sel.innerHTML = `<option value="">暂无项目，请先新建</option>`;
      } else {
        sel.innerHTML = state.projects.map((p) => {
          const selected = state.currentProject && p.id === state.currentProject.id ? "selected" : "";
          return `<option value="${esc(p.id)}" ${selected}>${esc(p.name || p.id)}</option>`;
        }).join("");
      }
    }

    if (emptyEl) emptyEl.classList.toggle("hidden", Boolean(state.currentProject));
    for (let i = 1; i <= 4; i++) {
      const pane = $(`#step-${i}`);
      if (!pane) continue;
      pane.classList.toggle("hidden", !state.currentProject || state.currentStep !== i);
    }
    updateStepperProgress();
  }

  function updateStepperProgress() {
    const p = state.currentProject;
    const hasPdf = Boolean(p?.pdf?.pages?.length);
    const hasImg = Boolean(p?.designs?.some((d) => d.active_image_id || d.images?.length));
    const hasVid = Boolean(p?.designs?.some((d) => d.active_video_id || d.videos?.length));
    const hasExp = Boolean(p?.editor?.exports?.length);
    const doneMap = { 1: hasPdf, 2: hasImg, 3: hasVid, 4: hasExp };

    $$(".step-tab").forEach((btn) => {
      const step = Number(btn.dataset.step);
      btn.classList.toggle("active", step === state.currentStep);
      btn.classList.toggle("done", Boolean(doneMap[step]) && step !== state.currentStep);
    });
  }

  function renderCurrentStep() {
    const p = state.currentProject;
    if (!p) return;
    if (state.currentStep === 1) window.STUDIO.pdfView?.render?.(p);
    else if (state.currentStep === 2) window.STUDIO.imagesView?.render?.(p);
    else if (state.currentStep === 3) window.STUDIO.videoView?.render?.(p);
    else if (state.currentStep === 4) window.STUDIO.editorView?.render?.(p);
  }

  function switchStep(n) {
    const target = Math.min(4, Math.max(1, Number(n) || 1));
    const prev = state.currentStep;
    if (prev === 4 && target !== 4) {
      window.STUDIO.editorView?.onLeave?.();
    }
    state.currentStep = target;
    try { localStorage.setItem("studio_current_step", String(target)); } catch (_) {}
    renderProjectSelector();

    if (state.currentProject) {
      if (target === 4) {
        if (window.STUDIO.editorView?.onEnter) {
          window.STUDIO.editorView.onEnter(state.currentProject);
        } else {
          window.STUDIO.editorView?.render?.(state.currentProject);
        }
      } else {
        renderCurrentStep();
      }
    }
  }

  async function refreshProject(projectId = state.currentProject?.id) {
    if (!projectId) return null;
    const data = await api(`/api/projects/${encodeURIComponent(projectId)}`);
    const proj = data.project || data;
    state.currentProject = proj;
    const idx = state.projects.findIndex((p) => p.id === proj.id);
    if (idx >= 0) state.projects[idx] = proj;
    else state.projects.unshift(proj);
    try { localStorage.setItem("studio_project_id", proj.id); } catch (_) {}
    renderProjectSelector();
    renderCurrentStep();
    return proj;
  }

  async function loadProjects(preferredId = "") {
    const data = await api("/api/projects");
    const list = Array.isArray(data) ? data : (data.projects || []);
    state.projects = list;

    let savedId = preferredId;
    if (!savedId) {
      try { savedId = localStorage.getItem("studio_project_id") || ""; } catch (_) {}
    }
    const target = list.find((p) => p.id === savedId) || list[0] || null;
    if (target) {
      await refreshProject(target.id);
    } else {
      state.currentProject = null;
      renderProjectSelector();
    }
  }

  function promptNewProject() {
    openModal({
      title: "新建设计作业项目",
      bodyHTML: `
        <form id="new-project-form" class="auth-form">
          <label class="field-group">
            <span>项目名称</span>
            <input id="new-project-name" class="input" type="text" placeholder="例如：滨水生态公园景观设计-张三" required />
          </label>
        </form>
      `,
      footerHTML: `
        <button type="button" class="btn btn-ghost" id="modal-cancel-btn">取消</button>
        <button type="submit" form="new-project-form" class="btn btn-primary">创建项目</button>
      `,
      onMount: ({ bodyEl, footerEl }) => {
        const input = $("#new-project-name", bodyEl);
        setTimeout(() => input?.focus(), 40);
        $("#modal-cancel-btn", footerEl)?.addEventListener("click", closeModal);
        $("#new-project-form", bodyEl)?.addEventListener("submit", async (e) => {
          e.preventDefault();
          const name = input?.value.trim();
          if (!name) return;
          try {
            const res = await api("/api/projects", { method: "POST", body: { name } });
            const created = res.project || res;
            closeModal();
            toast(`已创建项目「${created.name}」`, "ok");
            await loadProjects(created.id);
            switchStep(1);
          } catch (err) {
            toast(err.message, "err");
          }
        });
      },
    });
  }

  function promptRenameProject() {
    const proj = state.currentProject;
    if (!proj) return;
    openModal({
      title: "重命名项目",
      bodyHTML: `
        <form id="rename-project-form" class="auth-form">
          <label class="field-group">
            <span>新项目名称</span>
            <input id="rename-project-name" class="input" type="text" value="${esc(proj.name)}" required />
          </label>
        </form>
      `,
      footerHTML: `
        <button type="button" class="btn btn-ghost" id="modal-cancel-btn">取消</button>
        <button type="submit" form="rename-project-form" class="btn btn-primary">保存名称</button>
      `,
      onMount: ({ bodyEl, footerEl }) => {
        $("#modal-cancel-btn", footerEl)?.addEventListener("click", closeModal);
        $("#rename-project-form", bodyEl)?.addEventListener("submit", async (e) => {
          e.preventDefault();
          const name = $("#rename-project-name", bodyEl)?.value.trim();
          if (!name) return;
          try {
            await api(`/api/projects/${encodeURIComponent(proj.id)}`, { method: "PUT", body: { name } });
            closeModal();
            toast("项目名称已更新", "ok");
            await refreshProject(proj.id);
          } catch (err) {
            toast(err.message, "err");
          }
        });
      },
    });
  }

  function promptDeleteProject() {
    const proj = state.currentProject;
    if (!proj) return;
    openModal({
      title: "确认删除项目",
      bodyHTML: `<p>确定要永久删除项目 <strong>${esc(proj.name)}</strong> 及其关联的 PDF、图片与视频资产吗？此操作不可撤销。</p>`,
      footerHTML: `
        <button type="button" class="btn btn-ghost" id="modal-cancel-btn">取消</button>
        <button type="button" class="btn btn-danger-ghost" id="modal-confirm-del">确认删除</button>
      `,
      onMount: ({ footerEl }) => {
        $("#modal-cancel-btn", footerEl)?.addEventListener("click", closeModal);
        $("#modal-confirm-del", footerEl)?.addEventListener("click", async () => {
          try {
            await api(`/api/projects/${encodeURIComponent(proj.id)}`, { method: "DELETE" });
            closeModal();
            toast(`已删除项目「${proj.name}」`, "ok");
            await loadProjects();
          } catch (err) {
            toast(err.message, "err");
          }
        });
      },
    });
  }

  async function bootstrapSession() {
    try {
      const me = await api("/api/auth/me");
      if (me && (me.authenticated || me.username)) {
        state.user = { username: me.username || "admin" };
        const badge = $("#user-badge");
        if (badge) badge.textContent = `当前账号：${state.user.username}`;
        hideAuthOverlay();

        let savedStep = 1;
        try { savedStep = Number(localStorage.getItem("studio_current_step")) || 1; } catch (_) {}
        state.currentStep = Math.min(4, Math.max(1, savedStep));
        await loadProjects();
        if (state.currentStep === 4 && state.currentProject) {
          switchStep(4);
        }
        return;
      }
      showAuthOverlay();
    } catch (_) {
      showAuthOverlay();
    }
  }

  function bindGlobalEvents() {
    $("#login-form")?.addEventListener("submit", async (e) => {
      e.preventDefault();
      const username = $("#login-username")?.value.trim();
      const password = $("#login-password")?.value || "";
      const btn = $("#login-submit");
      if (btn) btn.disabled = true;
      try {
        await api("/api/auth/login", { method: "POST", body: { username, password } });
        toast("登录成功，欢迎使用 AI 视频工坊", "ok");
        await bootstrapSession();
      } catch (err) {
        showAuthOverlay(err.message || "账号或密码错误");
      } finally {
        if (btn) btn.disabled = false;
      }
    });

    $("#btn-logout")?.addEventListener("click", async () => {
      try { await api("/api/auth/logout", { method: "POST" }); } catch (_) {}
      state.user = null;
      state.currentProject = null;
      showAuthOverlay();
      toast("已安全退出登录", "info");
    });

    $("#project-select")?.addEventListener("change", async (e) => {
      const id = e.target.value;
      if (id) await refreshProject(id);
    });
    $("#btn-new-project")?.addEventListener("click", promptNewProject);
    $("#btn-empty-new-project")?.addEventListener("click", promptNewProject);
    $("#btn-rename-project")?.addEventListener("click", promptRenameProject);
    $("#btn-delete-project")?.addEventListener("click", promptDeleteProject);

    $$(".step-tab").forEach((btn) => {
      btn.addEventListener("click", () => switchStep(Number(btn.dataset.step)));
    });

    $("#modal-close")?.addEventListener("click", closeModal);
    $("#modal-backdrop")?.addEventListener("click", (e) => {
      if (e.target.id === "modal-backdrop") closeModal();
    });
    $("#lightbox-close")?.addEventListener("click", closeLightbox);
    $("#lightbox-backdrop")?.addEventListener("click", (e) => {
      if (e.target.id === "lightbox-backdrop") closeLightbox();
    });
  }

  // 同步暴露全局协同契约，供 step-pdf / step-images / step-video / step-editor 直接注册与调用
  window.STUDIO = {
    state,
    $,
    $$,
    esc,
    fmtSec,
    formatDurationCN,
    renderTaskProgressLines,
    summarizeBatchTasks,
    mediaUrl,
    api,
    toast,
    openModal,
    closeModal,
    openLightbox,
    closeLightbox,
    refreshProject,
    pollTask,
    switchStep,
    pdfView: null,
    imagesView: null,
    videoView: null,
    editorView: null,
  };

  document.addEventListener("DOMContentLoaded", () => {
    bindGlobalEvents();
    bootstrapSession();
  });
})();

