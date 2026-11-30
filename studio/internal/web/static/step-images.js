/* Step 2: 节点生图（Z-Image-Turbo 文生图 / Qwen-Image-Edit 图生图）、多图参考与画廊选优 */
(() => {
  const S = () => window.STUDIO;

  const ui = {
    nodeForm: {}, // nodeId -> { engine, prompt, size, steps, seed, ref_urls }
    batchEngine: "z_image",
    batchSize: "1280x720",
    batchRunning: false,
    batchProgress: null,
    nodeTasks: {}, // nodeId -> task
  };

  function getRoot() {
    return document.getElementById("step-2");
  }

  function getAvailableRefs(project, node) {
    const refs = [];
    if (node.ref_image_url) {
      refs.push({ url: node.ref_image_url, label: "节点参考图" });
    }
    const pages = project.pdf?.pages || [];
    for (const pg of pages) {
      if (pg.image_url) {
        refs.push({ url: pg.image_url, label: `PDF 第${pg.page_num}页` });
      }
    }
    for (const img of node.images || []) {
      if (img.url) refs.push({ url: img.url, label: `已生成 ${img.engine || ""}` });
    }
    return refs;
  }

  function ensureFormState(project, node) {
    if (!ui.nodeForm[node.id]) {
      const defaultRefs = node.ref_image_url
        ? [node.ref_image_url]
        : (node.page_nums?.length && project.pdf?.pages?.length
          ? project.pdf.pages.filter((p) => node.page_nums.includes(p.page_num)).slice(0, 2).map((p) => p.image_url)
          : []);
      ui.nodeForm[node.id] = {
        engine: "z_image",
        prompt: node.t2i_prompt || node.i2i_prompt || "",
        size: "1280x720",
        steps: 9,
        seed: -1,
        ref_urls: defaultRefs,
      };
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
    const doneCount = designs.filter((d) => d.active_image_id || d.images?.length).length;

    const batchProgressHTML = ui.batchProgress ? `
      <div class="task-inline-box" id="batch-img-progress" style="margin-top:12px">
        <div class="progress-wrap"><div class="progress-fill" style="width:${Math.min(100, ui.batchProgress.pct || 0)}%"></div></div>
        <div class="progress-meta">
          <span>${S().esc(ui.batchProgress.left || "NPU 5 串行生图队列执行中...")}</span>
          <span>${S().esc(ui.batchProgress.right || `${Math.round(ui.batchProgress.pct || 0)}%`)}</span>
        </div>
      </div>
    ` : "";

    root.innerHTML = `
      <div class="studio-card glass-panel">
        <div class="batch-bar">
          <div>
            <h3 class="card-title">Step 2 · 节点高清生图与版本选优
              <span class="badge ${doneCount === designs.length && designs.length > 0 ? "badge-ok" : "badge-accent"}">已定稿 ${doneCount} / ${designs.length}</span>
            </h3>
            <span class="card-sub">NPU 5（Z-Image-Turbo 与 Qwen-Image-Edit）共享串行锁，批量生成将按顺序排队执行，避免显存竞争。</span>
          </div>
          <div class="batch-controls">
            <select id="batch-img-engine" class="input-select" style="width:auto">
              <option value="z_image" ${ui.batchEngine === "z_image" ? "selected" : ""}>批量默认：Z-Image-Turbo 文生图</option>
              <option value="qwen_edit" ${ui.batchEngine === "qwen_edit" ? "selected" : ""}>批量默认：Qwen-Image-Edit 图生图</option>
            </select>
            <select id="batch-img-size" class="input-select" style="width:auto">
              <option value="1280x720" ${ui.batchSize === "1280x720" ? "selected" : ""}>1280x720 (16:9)</option>
              <option value="1024x1024" ${ui.batchSize === "1024x1024" ? "selected" : ""}>1024x1024 (1:1)</option>
              <option value="720x1280" ${ui.batchSize === "720x1280" ? "selected" : ""}>720x1280 (9:16)</option>
            </select>
            <button id="btn-batch-images" type="button" class="btn btn-primary" ${ui.batchRunning || designs.length === 0 ? "disabled" : ""}>
              ${ui.batchRunning ? "批量队列运行中..." : "一键批量生成全部未完成图片"}
            </button>
          </div>
        </div>
        ${batchProgressHTML}
      </div>

      ${designs.length === 0 ? `
        <div class="studio-card glass-panel">
          <p class="card-sub">当前暂无设计节点，请先返回 Step 1 上传 PDF 并解析或新增设计节点。</p>
          <button id="btn-back-step1" type="button" class="btn btn-ghost">返回 Step 1</button>
        </div>
      ` : `
        <div class="gen-list">
          ${designs.map((node, idx) => renderImageNodeCard(project, node, idx)).join("")}
        </div>
        <div class="step-cta-footer">
          <div>
            <strong>准备生成动态视频？</strong>
            <div class="card-sub">确保各设计节点已选定满意的定稿图片后，进入 Step 3 执行图生视频（H3-Video）。</div>
          </div>
          <button id="btn-goto-step3" type="button" class="btn btn-ok">进入第 3 步视频生成 →</button>
        </div>
      `}
    `;

    bindEvents(project, designs);
  }

  function renderImageNodeCard(project, node, idx) {
    const { esc, mediaUrl } = S();
    const form = ensureFormState(project, node);
    const refs = getAvailableRefs(project, node);
    const imgs = Array.isArray(node.images) ? node.images : [];
    const activeImg = imgs.find((i) => i.id === node.active_image_id) || imgs[imgs.length - 1] || null;
    const task = ui.nodeTasks[node.id];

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
          ${node.ref_image_url
            ? `<img class="gen-ref-preview" src="${esc(mediaUrl(node.ref_image_url))}" alt="${esc(node.title)}" data-preview-url="${esc(mediaUrl(node.ref_image_url))}" data-preview-title="${esc(node.title)} · 节点参考图" />`
            : `<div class="node-ref-empty">暂无局部裁切参考图</div>`}
          <div class="card-sub">${esc(node.subtitle || node.description || "无补充描述")}</div>
        </div>

        <div class="gen-col-params">
          <div class="params-grid-2">
            <label class="field-group">
              <span>生图引擎</span>
              <select class="input-select img-param" data-field="engine">
                <option value="z_image" ${form.engine === "z_image" ? "selected" : ""}>Z-Image-Turbo 文生图</option>
                <option value="qwen_edit" ${form.engine === "qwen_edit" ? "selected" : ""}>Qwen-Image-Edit 图生图</option>
              </select>
            </label>
            <label class="field-group">
              <span>输出分辨率</span>
              <select class="input-select img-param" data-field="size">
                <option value="1280x720" ${form.size === "1280x720" ? "selected" : ""}>1280x720 (16:9)</option>
                <option value="1024x1024" ${form.size === "1024x1024" ? "selected" : ""}>1024x1024 (1:1)</option>
                <option value="720x1280" ${form.size === "720x1280" ? "selected" : ""}>720x1280 (9:16)</option>
              </select>
            </label>
          </div>

          <div class="params-grid-2">
            <label class="field-group">
              <span>推理步数 (Steps)</span>
              <input type="number" min="1" max="50" class="input img-param" data-field="steps" value="${form.steps}" />
            </label>
            <label class="field-group">
              <span>随机种子 (Seed, -1随机)</span>
              <input type="number" class="input img-param" data-field="seed" value="${form.seed}" />
            </label>
          </div>

          <label class="field-group">
            <span>生图提示词</span>
            <textarea class="textarea img-param" data-field="prompt">${esc(form.prompt)}</textarea>
          </label>

          ${form.engine === "qwen_edit" ? `
            <div class="field-group">
              <span>图生图多图参考（最多选 4 张，当前已选 ${form.ref_urls.length} 张）</span>
              <div class="ref-picker-grid">
                ${refs.length === 0 ? `<span class="card-sub">暂无可选参考图</span>` : refs.map((r) => {
                  const selected = form.ref_urls.includes(r.url);
                  return `
                    <div class="ref-pick-item ${selected ? "selected" : ""}" data-ref-url="${esc(r.url)}" title="${esc(r.label)}">
                      <img src="${esc(mediaUrl(r.url))}" alt="${esc(r.label)}" loading="lazy" />
                      <span class="ref-pick-tag">${esc(r.label)}</span>
                    </div>
                  `;
                }).join("")}
              </div>
            </div>
          ` : ""}

          <div class="batch-controls">
            <button type="button" class="btn btn-primary btn-gen-single-img" data-node-id="${esc(node.id)}" ${task ? "disabled" : ""}>
              ${task ? "生成中..." : "生成当前节点图片"}
            </button>
          </div>
          ${taskBox}
        </div>

        <div class="gen-col-gallery">
          <div class="card-head" style="margin-bottom:0">
            <span class="field-label">定稿预览与历史版本 (${imgs.length})</span>
            ${activeImg ? `<span class="badge badge-ok">已定稿</span>` : `<span class="badge">待生成</span>`}
          </div>
          <div class="active-preview-box">
            ${activeImg
              ? `<img src="${esc(mediaUrl(activeImg.url))}" alt="${esc(node.title)}" data-preview-url="${esc(mediaUrl(activeImg.url))}" data-preview-title="${esc(node.title)} · 定稿图" style="cursor:zoom-in" />`
              : `<span class="card-sub">暂无生成图片</span>`}
          </div>
          ${imgs.length > 0 ? `
            <div class="asset-grid">
              ${imgs.map((img, i) => `
                <div class="asset-thumb ${img.id === activeImg?.id ? "active" : ""}" data-node-id="${esc(node.id)}" data-asset-id="${esc(img.id)}" title="点击切换为当前定稿图片">
                  <img src="${esc(mediaUrl(img.url))}" alt="版本 ${i + 1}" loading="lazy" />
                  <div class="asset-thumb-cap">#${i + 1} · ${esc(img.engine === "z_image" ? "Z-Image" : "Qwen-Edit")}</div>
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
    const box = document.getElementById("batch-img-progress");
    if (!box || !ui.batchProgress) return;
    const fill = box.querySelector(".progress-fill");
    const spans = box.querySelectorAll(".progress-meta span");
    if (fill) fill.style.width = `${Math.min(100, ui.batchProgress.pct || 0)}%`;
    if (spans[0]) spans[0].textContent = ui.batchProgress.left || "";
    if (spans[1]) spans[1].textContent = ui.batchProgress.right || "";
  }

  async function runSingleImage(project, nodeId) {
    const form = ui.nodeForm[nodeId];
    if (!form) return;
    try {
      const payload = {
        engine: form.engine,
        prompt: form.prompt,
        size: form.size,
        steps: Number(form.steps) || (form.engine === "z_image" ? 9 : 20),
        seed: Number(form.seed),
        ref_urls: form.engine === "qwen_edit" ? form.ref_urls : [],
      };
      const res = await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs/${encodeURIComponent(nodeId)}/generate-image`, {
        method: "POST",
        body: payload,
      });
      const taskId = res.task_id || res.task?.id;
      ui.nodeTasks[nodeId] = res.task || { status: "queued", progress: 2, stage_label: "等待 NPU 5 队列" };
      render(project);

      await S().pollTask(taskId, (t) => {
        ui.nodeTasks[nodeId] = t;
        patchNodeTaskBar(nodeId, t);
      });
      S().toast("节点图片生成完成", "ok");
    } catch (err) {
      S().toast(err.message, "err");
    } finally {
      delete ui.nodeTasks[nodeId];
      await S().refreshProject(project.id);
    }
  }

  async function runBatchImages(project) {
    const engine = ui.batchEngine || "z_image";
    const size = ui.batchSize || "1280x720";
    ui.batchRunning = true;
    const startAt = Date.now();
    ui.batchProgress = { pct: 2, left: "正在提交 NPU 5 批量生图队列...", right: "0%" };
    render(project);

    try {
      const res = await S().api(`/api/projects/${encodeURIComponent(project.id)}/generate-images-batch`, {
        method: "POST",
        body: { engine, size, only_missing: true },
      });
      const tasks = Array.isArray(res.tasks) && res.tasks.length > 0
        ? res.tasks
        : (Array.isArray(res.task_ids) ? res.task_ids : (res.task_id ? [res.task_id] : [])).map((id) => ({ id }));
      if (tasks.length === 0) {
        S().toast("所有设计节点均已有图片，无需重复生成", "info");
        return;
      }

      const tasksById = {};
      tasks.forEach((t, idx) => {
        const nodeId = t.params?.node_id || "";
        tasksById[t.id] = { status: "queued", queue_position: idx + 1, progress: 0, ...t };
        if (nodeId) ui.nodeTasks[nodeId] = tasksById[t.id];
      });
      ui.batchProgress = S().summarizeBatchTasks(tasksById, startAt, "批量生图");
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
            ui.batchProgress = S().summarizeBatchTasks(tasksById, startAt, "批量生图");
            patchBatchBar();
          });
          tasksById[item.id] = doneTask;
        } finally {
          if (nodeId) delete ui.nodeTasks[nodeId];
          await S().refreshProject(project.id);
        }
      }));

      const failCount = results.filter((r) => r.status === "rejected").length;
      if (failCount > 0) S().toast(`批量生图结束，成功 ${tasks.length - failCount} 个，失败 ${failCount} 个`, "warn");
      else S().toast(`批量生图完成，共处理 ${tasks.length} 个节点`, "ok");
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

    root.querySelector("#btn-back-step1")?.addEventListener("click", () => S().switchStep(1));
    root.querySelector("#btn-goto-step3")?.addEventListener("click", () => S().switchStep(3));
    root.querySelector("#batch-img-engine")?.addEventListener("change", (e) => { ui.batchEngine = e.target.value; });
    root.querySelector("#batch-img-size")?.addEventListener("change", (e) => { ui.batchSize = e.target.value; });
    root.querySelector("#btn-batch-images")?.addEventListener("click", () => runBatchImages(project));

    root.querySelectorAll("[data-preview-url]").forEach((el) => {
      el.addEventListener("click", () => {
        S().openLightbox(el.dataset.previewUrl, el.dataset.previewTitle || "图片预览");
      });
    });

    root.querySelectorAll(".gen-card").forEach((card) => {
      const nodeId = card.dataset.nodeId;
      const node = designs.find((d) => d.id === nodeId);
      const form = ui.nodeForm[nodeId];
      if (!node || !form) return;

      card.querySelectorAll(".img-param").forEach((el) => {
        el.addEventListener("change", () => {
          const f = el.dataset.field;
          form[f] = el.value;
          if (f === "engine") {
            form.steps = el.value === "z_image" ? 9 : 20;
            form.prompt = el.value === "z_image"
              ? (node.t2i_prompt || form.prompt)
              : (node.i2i_prompt || form.prompt);
            render(project);
          }
        });
        el.addEventListener("input", () => { form[el.dataset.field] = el.value; });
      });

      card.querySelectorAll(".ref-pick-item").forEach((item) => {
        item.addEventListener("click", () => {
          const url = item.dataset.refUrl;
          const idx = form.ref_urls.indexOf(url);
          if (idx >= 0) form.ref_urls.splice(idx, 1);
          else if (form.ref_urls.length < 4) form.ref_urls.push(url);
          else S().toast("图生图最多选择 4 张参考图", "warn");
          render(project);
        });
      });

      card.querySelector(".btn-gen-single-img")?.addEventListener("click", () => runSingleImage(project, nodeId));

      card.querySelectorAll(".asset-thumb").forEach((thumb) => {
        thumb.addEventListener("click", async () => {
          const assetId = thumb.dataset.assetId;
          try {
            await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs/${encodeURIComponent(nodeId)}/active`, {
              method: "PUT",
              body: { active_image_id: assetId },
            });
            S().toast("已切换当前节点定稿图片", "ok");
            await S().refreshProject(project.id);
          } catch (err) {
            S().toast(err.message, "err");
          }
        });
      });
    });
  }

  window.STUDIO.imagesView = { render };
})();
