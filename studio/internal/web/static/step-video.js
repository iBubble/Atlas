/* Step 3: 图生视频（H3-Video）、Turbo 4步极速模式与进度监控 */
(() => {
  const S = () => window.STUDIO;

  const ui = {
    nodeForm: {}, // nodeId -> { prompt, duration, fps, turbo_mode, steps, flow_shift, seed, anti_liquify, first_frame_url, last_frame_url }
    batchTurbo: "default",
    batchDuration: 5,
    batchAntiLiquify: false,
    batchRunning: false,
    batchProgress: null,
    nodeTasks: {}, // nodeId -> task
  };

  function getRoot() {
    return document.getElementById("step-3");
  }

  function getActiveImage(node) {
    const imgs = node.images || [];
    return imgs.find((i) => i.id === node.active_image_id) || imgs[imgs.length - 1] || null;
  }

  function getActiveVideo(node) {
    const vids = node.videos || [];
    return vids.find((v) => v.id === node.active_video_id) || vids[vids.length - 1] || null;
  }

  function ensureFormState(node) {
    const activeImg = getActiveImage(node);
    const defaultFirst = activeImg?.url || node.ref_image_url || "";
    if (!ui.nodeForm[node.id]) {
      ui.nodeForm[node.id] = {
        prompt: node.video_prompt || node.description || "",
        duration: 5,
        fps: 24,
        turbo_mode: "default",
        steps: 21,
        flow_shift: 5,
        seed: -1,
        aspect_ratio: "16:9",
        anti_liquify: false,
        first_frame_url: defaultFirst,
        last_frame_url: "",
      };
    } else if (!ui.nodeForm[node.id].first_frame_url && defaultFirst) {
      ui.nodeForm[node.id].first_frame_url = defaultFirst;
    }
    return ui.nodeForm[node.id];
  }

  function render(project) {
    const root = getRoot();
    if (!root) return;
    if (!project) {
      root.innerHTML = "";
      return;
    }

    const designs = Array.isArray(project.designs) ? project.designs : [];
    const doneCount = designs.filter((d) => d.active_video_id || d.videos?.length).length;

    const batchBox = ui.batchProgress ? `
      <div class="task-inline-box" id="batch-vid-progress" style="margin-top:12px">
        <div class="progress-wrap"><div class="progress-fill" style="width:${Math.min(100, ui.batchProgress.pct || 0)}%"></div></div>
        <div class="progress-meta">
          <span>${S().esc(ui.batchProgress.left || "H3-Video NPU 6-7 串行视频生成中...")}</span>
          <span>${S().esc(ui.batchProgress.right || `${Math.round(ui.batchProgress.pct || 0)}%`)}</span>
        </div>
      </div>
    ` : "";

    root.innerHTML = `
      <div class="studio-card glass-panel">
        <div class="batch-bar">
          <div>
            <h3 class="card-title">Step 3 · 节点图生视频与运镜生成
              <span class="badge ${doneCount === designs.length && designs.length > 0 ? "badge-ok" : "badge-accent"}">已生成 ${doneCount} / ${designs.length}</span>
            </h3>
            <span class="card-sub">H3-Video 运行于 NPU 6-7 串行队列，支持实时 tqdm 步数与 ETA 追踪；可切换 Turbo 4步极速模式或标准 21步高质量模式。视频片段将自动保存为纯净无声画面，背景音乐与旁白配音可在第 4 步自动生成或手动添加。</span>
          </div>
          <div class="batch-controls">
            <select id="batch-vid-turbo" class="input-select" style="width:auto">
              <option value="default" ${ui.batchTurbo === "default" ? "selected" : ""}>批量模式：默认高质量 (21步)</option>
              <option value="fl2v_4step" ${ui.batchTurbo === "fl2v_4step" ? "selected" : ""}>批量模式：Turbo 4步极速</option>
            </select>
            <select id="batch-vid-duration" class="input-select" style="width:auto">
              <option value="5" ${Number(ui.batchDuration) === 5 ? "selected" : ""}>时长：5 秒</option>
              <option value="10" ${Number(ui.batchDuration) === 10 ? "selected" : ""}>时长：10 秒</option>
            </select>
            <label style="display:flex;align-items:center;gap:6px;font-size:13px;cursor:pointer">
              <input id="batch-vid-anti-liquify" type="checkbox" ${ui.batchAntiLiquify ? "checked" : ""} />
              <span>🛡️ 防液化高画质</span>
            </label>
            <button id="btn-batch-videos" type="button" class="btn btn-primary" ${ui.batchRunning || designs.length === 0 ? "disabled" : ""}>
              ${ui.batchRunning ? "视频队列生成中..." : "一键批量生成全部视频"}
            </button>
          </div>
        </div>
        ${batchBox}
      </div>

      ${designs.length === 0 ? `
        <div class="studio-card glass-panel">
          <p class="card-sub">暂无设计节点，请先在 Step 1 解析设计节点并在 Step 2 生成定稿图片。</p>
          <button id="btn-back-step2" type="button" class="btn btn-ghost">返回 Step 2</button>
        </div>
      ` : `
        <div class="gen-list">
          ${designs.map((node, idx) => renderVideoNodeCard(node, idx)).join("")}
        </div>
        <div class="step-cta-footer">
          <div>
            <strong>完成全部视频分段后，一键进入后期剪辑台</strong>
            <div class="card-sub">系统将自动把各节点定稿视频、片头标题、节点角标与解说字幕同步至 Step 4 多轨时间轴。</div>
          </div>
          <button id="btn-sync-to-editor" type="button" class="btn btn-ok btn-lg">同步已选视频与字幕，进入第 4 步视频剪辑 →</button>
        </div>
      `}
    `;

    bindEvents(project, designs);
  }

  function renderVideoNodeCard(node, idx) {
    const { esc, mediaUrl, fmtSec } = S();
    const form = ensureFormState(node);
    const activeImg = getActiveImage(node);
    const activeVid = getActiveVideo(node);
    const imgs = Array.isArray(node.images) ? node.images : [];
    const vids = Array.isArray(node.videos) ? node.videos : [];
    const task = ui.nodeTasks[node.id];

    const frameOptions = [];
    if (activeImg) frameOptions.push({ url: activeImg.url, label: "Step2 定稿图" });
    imgs.forEach((im, i) => {
      if (!activeImg || im.id !== activeImg.id) {
        frameOptions.push({ url: im.url, label: `生图版本 #${i + 1}` });
      }
    });
    if (node.ref_image_url) frameOptions.push({ url: node.ref_image_url, label: "节点参考图" });

    const taskLines = task ? S().renderTaskProgressLines(task) : null;
    const taskBox = taskLines ? `
      <div class="task-inline-box">
        <div class="progress-wrap"><div class="progress-fill" style="width:${taskLines.pct}%"></div></div>
        <div class="progress-meta">
          <span>${esc(taskLines.left)}</span>
          <span>${esc(taskLines.right)}</span>
        </div>
      </div>
    ` : "";

    return `
      <div class="gen-card glass-panel" data-node-id="${esc(node.id)}">
        <div class="gen-col-ref">
          <div class="batch-controls">
            <span class="badge ${node.kind === "overview" ? "badge-accent" : ""}">${node.kind === "overview" ? "整体全景" : `局部 #${idx + 1}`}</span>
            <strong>${esc(node.title || "未命名节点")}</strong>
          </div>
          ${form.first_frame_url
            ? `<img class="gen-ref-preview" src="${esc(mediaUrl(form.first_frame_url))}" alt="首帧" data-preview-url="${esc(mediaUrl(form.first_frame_url))}" data-preview-title="${esc(node.title)} · 首帧图" />`
            : `<div class="node-ref-empty">尚未选定首帧图片，请先在 Step 2 生成图片</div>`}
          <label class="field-group">
            <span>首帧图片</span>
            <select class="input-select vid-param" data-field="first_frame_url">
              ${frameOptions.length === 0 ? `<option value="">无可用图片</option>` : frameOptions.map((o) => `
                <option value="${esc(o.url)}" ${form.first_frame_url === o.url ? "selected" : ""}>${esc(o.label)}</option>
              `).join("")}
            </select>
          </label>
          <label class="field-group">
            <span>可选尾帧图片 (FL2V)</span>
            <select class="input-select vid-param" data-field="last_frame_url">
              <option value="">不使用尾帧（仅首帧生视频）</option>
              ${frameOptions.map((o) => `
                <option value="${esc(o.url)}" ${form.last_frame_url === o.url ? "selected" : ""}>${esc(o.label)}</option>
              `).join("")}
            </select>
          </label>
        </div>

        <div class="gen-col-params">
          <div class="params-grid-3">
            <label class="field-group">
              <span>推理模式</span>
              <select class="input-select vid-param" data-field="turbo_mode">
                <option value="default" ${form.turbo_mode === "default" ? "selected" : ""}>默认高质量 (21步)</option>
                <option value="fl2v_4step" ${form.turbo_mode === "fl2v_4step" ? "selected" : ""}>Turbo 4步极速</option>
              </select>
            </label>
            <label class="field-group">
              <span>视频时长</span>
              <select class="input-select vid-param" data-field="duration">
                <option value="5" ${Number(form.duration) === 5 ? "selected" : ""}>5 秒</option>
                <option value="10" ${Number(form.duration) === 10 ? "selected" : ""}>10 秒</option>
              </select>
            </label>
            <label class="field-group">
              <span>帧率 (固定 24 FPS)</span>
              <input type="number" class="input" value="24" readonly disabled title="MiniMax-H3 模型原生输出帧率固定为 24 fps，不可更改" style="opacity:0.75;cursor:not-allowed" />
            </label>
          </div>

          <div class="params-grid-3">
            <label class="field-group">
              <span>推理步数 (Steps)</span>
              <input type="number" class="input vid-param" data-field="steps" value="${form.steps}" min="1" max="50" />
            </label>
            <label class="field-group">
              <span>Flow Shift</span>
              <input type="number" step="0.5" class="input vid-param" data-field="flow_shift" value="${form.flow_shift}" />
            </label>
            <label class="field-group">
              <span>随机种子 (Seed)</span>
              <input type="number" class="input vid-param" data-field="seed" value="${form.seed}" />
            </label>
          </div>
          <label class="field-group">
            <span>画面比例 (Aspect Ratio)</span>
            <select class="input-select vid-param" data-field="aspect_ratio">
              <option value="16:9" ${form.aspect_ratio === "16:9" ? "selected" : ""}>16:9 横屏高清</option>
              <option value="1:1" ${form.aspect_ratio === "1:1" ? "selected" : ""}>1:1 方形</option>
              <option value="9:16" ${form.aspect_ratio === "9:16" ? "selected" : ""}>9:16 竖屏</option>
            </select>
          </label>
          <label class="field-group" style="display:flex;flex-direction:row;align-items:center;gap:8px;cursor:pointer">
            <input type="checkbox" class="vid-param" data-field="anti_liquify" ${form.anti_liquify ? "checked" : ""} />
            <span>🛡️ 开启防液化高画质优化（默认不勾选 · 极速 2–3 分钟；勾选后耗时显著增加）</span>
          </label>

          <label class="field-group">
            <span>图生视频提示词（运镜与环境微动）</span>
            <textarea class="textarea vid-param" data-field="prompt">${esc(form.prompt)}</textarea>
          </label>

          <div class="batch-controls">
            <button type="button" class="btn btn-primary btn-gen-single-vid" data-node-id="${esc(node.id)}" ${task || !form.first_frame_url ? "disabled" : ""}>
              ${task ? "视频生成中..." : "生成当前节点视频"}
            </button>
          </div>
          ${taskBox}
        </div>

        <div class="gen-col-gallery">
          <div class="card-head" style="margin-bottom:0">
            <span class="field-label">定稿视频预览与历史版本 (${vids.length})</span>
            ${activeVid ? `<span class="badge badge-ok">已定稿</span>` : `<span class="badge">待生成</span>`}
          </div>
          <div class="active-preview-box">
            ${activeVid
              ? `<video src="${esc(mediaUrl(activeVid.url))}" controls preload="metadata"></video>`
              : `<span class="card-sub">暂无生成视频</span>`}
          </div>
          ${vids.length > 0 ? `
            <div class="asset-grid">
              ${vids.map((v, i) => `
                <div class="asset-thumb ${v.id === activeVid?.id ? "active" : ""}" data-node-id="${esc(node.id)}" data-asset-id="${esc(v.id)}" title="点击设为当前定稿视频">
                  <video src="${esc(mediaUrl(v.url))}" muted preload="metadata"></video>
                  <div class="asset-thumb-cap">#${i + 1} · ${v.duration || 5}s ${v.turbo_mode === "fl2v_4step" ? "Turbo" : "21步"}</div>
                </div>
              `).join("")}
            </div>
          ` : ""}
        </div>
      </div>
    `;
  }

  function patchNodeTaskBar(nodeId, task) {
    const card = getRoot()?.querySelector(`.gen-card[data-node-id="${CSS.escape(nodeId)}"]`);
    const box = card?.querySelector(".task-inline-box");
    if (!box) return;
    const lines = S().renderTaskProgressLines(task);
    const fill = box.querySelector(".progress-fill");
    const spans = box.querySelectorAll(".progress-meta span");
    if (fill) fill.style.width = `${lines.pct}%`;
    if (spans[0]) spans[0].textContent = lines.left;
    if (spans[1]) spans[1].textContent = lines.right;
  }

  function patchBatchBar() {
    const box = document.getElementById("batch-vid-progress");
    if (!box || !ui.batchProgress) return;
    const fill = box.querySelector(".progress-fill");
    const spans = box.querySelectorAll(".progress-meta span");
    if (fill) fill.style.width = `${Math.min(100, ui.batchProgress.pct || 0)}%`;
    if (spans[0]) spans[0].textContent = ui.batchProgress.left || "";
    if (spans[1]) spans[1].textContent = ui.batchProgress.right || "";
  }

  async function runSingleVideo(project, nodeId) {
    const form = ui.nodeForm[nodeId];
    if (!form) return;
    try {
      const payload = {
        prompt: form.prompt,
        duration: Number(form.duration) || 5,
        fps: 24,
        turbo_mode: form.turbo_mode || "default",
        steps: form.turbo_mode === "fl2v_4step"
          ? ((Number(form.steps) === 4 || !Number(form.steps)) ? 5 : Number(form.steps))
          : (Number(form.steps) || 21),
        flow_shift: Number(form.flow_shift) || (form.turbo_mode === "fl2v_4step" ? 6 : 5),
        seed: Number(form.seed),
        aspect_ratio: form.aspect_ratio || "16:9",
        anti_liquify: Boolean(form.anti_liquify),
        first_frame_url: form.first_frame_url,
        last_frame_url: form.last_frame_url || "",
      };
      const res = await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs/${encodeURIComponent(nodeId)}/generate-video`, {
        method: "POST",
        body: payload,
      });
      const taskId = res.task_id || res.task?.id;
      ui.nodeTasks[nodeId] = res.task || { status: "queued", progress: 2, stage_label: "等待 H3-Video 队列" };
      render(project);

      await S().pollTask(taskId, (t) => {
        ui.nodeTasks[nodeId] = t;
        patchNodeTaskBar(nodeId, t);
      });
      S().toast("节点视频生成完成", "ok");
    } catch (err) {
      S().toast(err.message, "err");
    } finally {
      delete ui.nodeTasks[nodeId];
      await S().refreshProject(project.id);
    }
  }

  async function runBatchVideos(project) {
    const turboMode = ui.batchTurbo || "default";
    const duration = Number(ui.batchDuration) || 5;
    ui.batchRunning = true;
    const startAt = Date.now();
    ui.batchProgress = { pct: 2, left: "正在提交 H3-Video 批量队列...", right: "0%" };
    render(project);

    try {
      const res = await S().api(`/api/projects/${encodeURIComponent(project.id)}/generate-videos-batch`, {
        method: "POST",
        body: {
          turbo_mode: turboMode,
          duration,
          steps: turboMode === "fl2v_4step" ? 5 : 21,
          flow_shift: turboMode === "fl2v_4step" ? 6 : 5,
          anti_liquify: Boolean(ui.batchAntiLiquify),
          only_missing: true,
        },
      });
      const tasks = Array.isArray(res.tasks) && res.tasks.length > 0
        ? res.tasks
        : (Array.isArray(res.task_ids) ? res.task_ids : (res.task_id ? [res.task_id] : [])).map((id) => ({ id }));
      if (tasks.length === 0) {
        S().toast("所有节点均已有生成视频", "info");
        return;
      }

      const tasksById = {};
      tasks.forEach((t, idx) => {
        const nodeId = t.params?.node_id || "";
        tasksById[t.id] = { status: "queued", queue_position: idx + 1, progress: 0, ...t };
        if (nodeId) ui.nodeTasks[nodeId] = tasksById[t.id];
      });
      ui.batchProgress = S().summarizeBatchTasks(tasksById, startAt, "批量生成视频");
      render(project);

      const results = await Promise.allSettled(tasks.map(async (item) => {
        const nodeId = item.params?.node_id || "";
        try {
          const doneTask = await S().pollTask(item.id, (t) => {
            tasksById[item.id] = t;
            if (nodeId) {
              ui.nodeTasks[nodeId] = t;
              patchNodeTaskBar(nodeId, t);
            }
            ui.batchProgress = S().summarizeBatchTasks(tasksById, startAt, "批量生成视频");
            patchBatchBar();
          });
          tasksById[item.id] = doneTask;
        } finally {
          if (nodeId) delete ui.nodeTasks[nodeId];
          await S().refreshProject(project.id);
        }
      }));

      const failCount = results.filter((r) => r.status === "rejected").length;
      if (failCount > 0) S().toast(`批量视频结束，成功 ${tasks.length - failCount} 个，失败 ${failCount} 个`, "warn");
      else S().toast(`批量视频生成完成，共 ${tasks.length} 个分段`, "ok");
    } catch (err) {
      S().toast(err.message, "err");
    } finally {
      ui.batchRunning = false;
      ui.batchProgress = null;
      await S().refreshProject(project.id);
    }
  }

  function bindEvents(project, designs) {
    const root = getRoot();
    if (!root) return;

    root.querySelector("#btn-back-step2")?.addEventListener("click", () => S().switchStep(2));
    root.querySelector("#batch-vid-turbo")?.addEventListener("change", (e) => { ui.batchTurbo = e.target.value; });
    root.querySelector("#batch-vid-duration")?.addEventListener("change", (e) => { ui.batchDuration = Number(e.target.value) || 5; });
    root.querySelector("#batch-vid-anti-liquify")?.addEventListener("change", (e) => { ui.batchAntiLiquify = e.target.checked; });
    root.querySelector("#btn-batch-videos")?.addEventListener("click", () => runBatchVideos(project));

    root.querySelector("#btn-sync-to-editor")?.addEventListener("click", async () => {
      const btn = root.querySelector("#btn-sync-to-editor");
      if (btn) btn.disabled = true;
      try {
        await S().api(`/api/projects/${encodeURIComponent(project.id)}/editor/sync-from-designs`, {
          method: "POST",
          body: {},
        });
        await S().refreshProject(project.id);
        S().toast("已将定稿视频与字幕同步至第 4 步剪辑台", "ok");
        S().switchStep(4);
      } catch (err) {
        S().toast(err.message, "err");
      } finally {
        if (btn) btn.disabled = false;
      }
    });

    root.querySelectorAll("[data-preview-url]").forEach((el) => {
      el.addEventListener("click", () => {
        S().openLightbox(el.dataset.previewUrl, el.dataset.previewTitle || "首帧预览");
      });
    });

    root.querySelectorAll(".gen-card").forEach((card) => {
      const nodeId = card.dataset.nodeId;
      const form = ui.nodeForm[nodeId];
      if (!form) return;

      card.querySelectorAll(".vid-param").forEach((el) => {
        el.addEventListener("change", () => {
          const f = el.dataset.field;
          form[f] = el.type === "checkbox" ? el.checked : el.value;
          if (f === "turbo_mode") {
            form.steps = el.value === "fl2v_4step" ? 5 : 21;
            form.flow_shift = el.value === "fl2v_4step" ? 6 : 5;
            render(project);
          } else if (f === "first_frame_url") {
            render(project);
          }
        });
        el.addEventListener("input", () => {
          if (el.type !== "checkbox") form[el.dataset.field] = el.value;
        });
      });

      card.querySelector(".btn-gen-single-vid")?.addEventListener("click", () => runSingleVideo(project, nodeId));

      card.querySelectorAll(".asset-thumb").forEach((thumb) => {
        thumb.addEventListener("click", async () => {
          const assetId = thumb.dataset.assetId;
          try {
            await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs/${encodeURIComponent(nodeId)}/active`, {
              method: "PUT",
              body: { active_video_id: assetId },
            });
            S().toast("已切换当前节点定稿视频", "ok");
            await S().refreshProject(project.id);
          } catch (err) {
            S().toast(err.message, "err");
          }
        });
      });
    });
  }

  window.STUDIO.videoView = { render };
})();
