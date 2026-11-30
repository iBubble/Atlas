/* Step 1: PDF 上传、多模态深度解析与交互式节点框选裁切 */
(() => {
  const S = () => window.STUDIO;

  const ui = {
    selectedPageNum: 1,
    cropNodeId: "",
    cropRect: null, // 归一化 { x, y, w, h }
    dragging: false,
    dragStart: null,
    analyzingTaskId: "",
    analyzeProgress: null,
  };

  function getStep1Root() {
    return document.getElementById("step-1");
  }

  function render(project) {
    const root = getStep1Root();
    if (!root) return;
    if (!project) {
      root.innerHTML = "";
      return;
    }

    const pdf = project.pdf;
    const analysis = project.analysis;
    const designs = Array.isArray(project.designs) ? project.designs : [];
    const pages = (pdf && Array.isArray(pdf.pages)) ? pdf.pages : [];
    if (pages.length > 0 && !pages.some((p) => p.page_num === ui.selectedPageNum)) {
      ui.selectedPageNum = pages[0].page_num;
    }

    root.innerHTML = `
      <div class="step1-layout">
        <div class="step1-left">
          ${renderPdfSection(project, pdf, pages)}
          ${renderAnalysisSection(analysis)}
        </div>
        <div class="step1-right">
          ${renderNodesSection(project, designs, pages)}
        </div>
      </div>
    `;
    bindStep1Events(project, pages, designs);
  }

  function renderPdfSection(project, pdf, pages) {
    const { esc, mediaUrl, renderTaskProgressLines } = S();
    const hasPages = pages.length > 0;
    const taskLines = ui.analyzeProgress ? renderTaskProgressLines(ui.analyzeProgress) : null;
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
      <div class="studio-card glass-panel">
        <div class="card-head">
          <h3 class="card-title">1. 学生作业 PDF 上传与页面预览
            ${hasPages ? `<span class="badge badge-ok">已解析 ${pages.length} 页</span>` : `<span class="badge">待上传</span>`}
          </h3>
          ${pdf?.filename ? `<span class="card-sub">${esc(pdf.filename)}</span>` : ""}
        </div>

        <div id="pdf-dropzone" class="pdf-dropzone" tabindex="0">
          <input id="pdf-file-input" type="file" accept=".pdf,application/pdf" class="hidden" />
          <div class="dropzone-main">
            <strong>拖拽学生设计作业 PDF 到此处，或点击选择文件上传</strong>
            <span class="card-sub">后端自动调用 pdftoppm 渲染高清页图并提取排版文本，支持多页图册与展板 PDF</span>
          </div>
          <button id="btn-pick-pdf" type="button" class="btn btn-primary btn-sm">${hasPages ? "重新上传 PDF" : "选择 PDF 文件"}</button>
        </div>

        ${hasPages ? `
          <div class="pdf-pages-grid">
            ${pages.map((pg) => `
              <div class="pdf-page-thumb ${pg.page_num === ui.selectedPageNum ? "active" : ""}" data-page="${pg.page_num}">
                <img src="${esc(mediaUrl(pg.thumb_url || pg.image_url))}" alt="第 ${pg.page_num} 页" loading="lazy" />
                <div class="pdf-page-meta">
                  <span>第 ${pg.page_num} 页</span>
                  <button type="button" class="btn-link" data-preview-url="${esc(mediaUrl(pg.image_url))}" data-preview-title="第 ${pg.page_num} 页原图">放大</button>
                </div>
              </div>
            `).join("")}
          </div>

          <div class="analyze-toolbar">
            <div class="analyze-inputs">
              <label class="field-group">
                <span>分析页码范围（可选）</span>
                <input id="analyze-page-range" class="input" type="text" placeholder="留空分析全部，例如 1-6,8" />
              </label>
              <label class="field-group">
                <span>补充分析指令（可选）</span>
                <input id="analyze-extra-prompt" class="input" type="text" placeholder="例如：重点关注夜景灯光、滨水景观节点与材质表现" />
              </label>
            </div>
            <button id="btn-run-analyze" type="button" class="btn btn-primary" ${ui.analyzingTaskId ? "disabled" : ""}>
              ${ui.analyzingTaskId ? "多模态解析中..." : "Qwen3.8 多模态深度解析"}
            </button>
          </div>
          ${taskBox}
        ` : ""}
      </div>
    `;
  }

  function renderAnalysisSection(analysis) {
    const { esc } = S();
    if (!analysis) {
      return `
        <div class="studio-card glass-panel">
          <div class="card-head"><h3 class="card-title">2. 全局设计分析与风格规范</h3></div>
          <p class="card-sub">上传 PDF 并运行「Qwen3.8 多模态深度解析」后，此处将展示作品标题、作者/班级、核心理念与全案视觉风格规范（style_bible）。</p>
        </div>
      `;
    }
    return `
      <div class="studio-card glass-panel analysis-card">
        <div class="card-head">
          <h3 class="card-title">2. 全局设计分析与风格规范</h3>
          <span class="badge badge-accent">AI 提取完成</span>
        </div>
        <div class="analysis-grid">
          <div class="analysis-item"><span>作品标题</span><strong>${esc(analysis.title || "未命名作品")}</strong></div>
          <div class="analysis-item"><span>作者 / 班级</span><strong>${esc([analysis.author, analysis.class_info].filter(Boolean).join(" · ") || "未识别")}</strong></div>
          <div class="analysis-item"><span>设计主题</span><strong>${esc(analysis.theme || "-")}</strong></div>
          <div class="analysis-item"><span>全景页码</span><strong>${esc((analysis.overall_pages || []).join(", ") || "-")}</strong></div>
        </div>
        <div class="analysis-block">
          <label class="field-label">设计理念</label>
          <p>${esc(analysis.design_concept || "暂无")}</p>
        </div>
        <div class="analysis-block">
          <label class="field-label">全案视觉风格规范 (Style Bible)</label>
          <p class="style-bible-text">${esc(analysis.style_bible || "暂无")}</p>
        </div>
      </div>
    `;
  }

  function renderNodesSection(project, designs, pages) {
    const { esc, mediaUrl } = S();
    const cropNode = designs.find((d) => d.id === ui.cropNodeId);
    const cropPage = pages.find((p) => p.page_num === ui.selectedPageNum) || pages[0];

    const cropBoxHTML = (cropNode && cropPage) ? `
      <div class="crop-workspace">
        <div class="crop-toolbar">
          <div>
            <strong>交互式原页局部裁切</strong>
            <span class="card-sub">当前节点：${esc(cropNode.title)} · 正在查看第 ${cropPage.page_num} 页（在画布上拖拽矩形框）</span>
          </div>
          <div class="batch-controls">
            <select id="crop-page-select" class="input-select" style="width:auto">
              ${pages.map((p) => `<option value="${p.page_num}" ${p.page_num === cropPage.page_num ? "selected" : ""}>第 ${p.page_num} 页</option>`).join("")}
            </select>
            <button id="btn-confirm-crop" type="button" class="btn btn-ok btn-sm" ${ui.cropRect ? "" : "disabled"}>确认裁切为参考图</button>
            <button id="btn-cancel-crop" type="button" class="btn btn-ghost btn-sm">收起框选</button>
          </div>
        </div>
        <div class="crop-canvas-wrap">
          <canvas id="pdf-crop-canvas" class="crop-canvas" data-src="${esc(mediaUrl(cropPage.image_url))}"></canvas>
        </div>
        <div class="progress-meta">
          <span id="crop-rect-info">${ui.cropRect ? `选区: x=${(ui.cropRect.x * 100).toFixed(1)}%, y=${(ui.cropRect.y * 100).toFixed(1)}%, w=${(ui.cropRect.w * 100).toFixed(1)}%, h=${(ui.cropRect.h * 100).toFixed(1)}%` : "请在上方图片中按住鼠标左键拖拽选区"}</span>
        </div>
      </div>
    ` : "";

    return `
      <div class="studio-card glass-panel nodes-panel">
        <div class="card-head">
          <h3 class="card-title">3. 设计节点拆解与提示词编辑
            <span class="badge">${designs.length} 个节点</span>
          </h3>
          <div class="batch-controls">
            <button id="btn-add-node" type="button" class="btn btn-ghost btn-sm">+ 新增局部节点</button>
            <button id="btn-save-nodes" type="button" class="btn btn-primary btn-sm">保存节点修改</button>
          </div>
        </div>

        <div class="nodes-scroll-area">
          ${cropBoxHTML}

          <div class="node-list">
            ${designs.length === 0 ? `<p class="card-sub">暂无设计节点。您可以运行上方「Qwen3.8 多模态深度解析」自动生成，或点击「+ 新增局部节点」手动创建。</p>` : ""}
            ${designs.map((node, idx) => renderNodeCard(node, idx, pages.length > 0)).join("")}
          </div>
        </div>

        ${designs.length > 0 ? `
          <div class="step-cta-footer">
            <div>
              <strong>Step 1 已就绪</strong>
              <div class="card-sub">确认节点提示词与局部参考图无误后，可前往 Step 2 批量生成高清概念图。</div>
            </div>
            <button id="btn-goto-step2" type="button" class="btn btn-ok">保存并进入第 2 步生图 →</button>
          </div>
        ` : ""}
      </div>
    `;
  }

  function renderNodeCard(node, idx, hasPdf) {
    const { esc, mediaUrl } = S();
    const isOverview = node.kind === "overview";
    const refUrl = node.ref_image_url ? mediaUrl(node.ref_image_url, false) : "";
    return `
      <div class="node-card" data-node-id="${esc(node.id)}">
        <div class="node-card-head">
          <div class="batch-controls">
            <span class="badge ${isOverview ? "badge-accent" : ""}">${isOverview ? "整体全景" : `局部节点 #${idx + 1}`}</span>
            <strong>${esc(node.title || "未命名节点")}</strong>
          </div>
          <div class="batch-controls">
            ${hasPdf ? `<button type="button" class="btn btn-ghost btn-sm btn-open-crop" data-node-id="${esc(node.id)}">框选 PDF 裁切</button>` : ""}
            <label class="btn btn-ghost btn-sm" style="margin:0">
              上传参考图
              <input type="file" accept="image/*" class="hidden input-upload-ref" data-node-id="${esc(node.id)}" />
            </label>
            <button type="button" class="btn btn-danger-ghost btn-sm btn-del-node" data-node-id="${esc(node.id)}">删除</button>
          </div>
        </div>

        <div class="node-grid">
          <div class="node-ref-box">
            ${refUrl
              ? `<img class="node-ref-img" src="${esc(refUrl)}" alt="${esc(node.title)}" data-preview-url="${esc(refUrl)}" data-preview-title="${esc(node.title)} · 参考图" />`
              : `<div class="node-ref-empty">尚未设置参考图，可框选 PDF 裁切或上传</div>`}
            <span class="card-sub">关联页码: ${esc((node.page_nums || []).join(", ") || "未指定")}</span>
          </div>

          <div class="node-fields">
            <div class="node-row-2">
              <label class="field-group">
                <span>节点名称</span>
                <input class="input node-input" data-field="title" value="${esc(node.title || "")}" />
              </label>
              <label class="field-group">
                <span>副标题 / 节点类型</span>
                <div class="node-row-2">
                  <input class="input node-input" data-field="subtitle" value="${esc(node.subtitle || "")}" placeholder="副标题" />
                  <select class="input-select node-input" data-field="kind">
                    <option value="overview" ${isOverview ? "selected" : ""}>整体全景</option>
                    <option value="detail" ${!isOverview ? "selected" : ""}>局部设计</option>
                  </select>
                </div>
              </label>
            </div>

            <div class="node-row-2">
              <label class="field-group">
                <span>关联页码 (逗号分隔)</span>
                <input class="input node-input" data-field="page_nums" value="${esc((node.page_nums || []).join(","))}" placeholder="例如 1,2" />
              </label>
              <label class="field-group">
                <span>默认视频字幕 / 解说词</span>
                <input class="input node-input" data-field="default_caption" value="${esc(node.default_caption || "")}" />
              </label>
            </div>

            <label class="field-group">
              <span>节点设计说明</span>
              <textarea class="textarea node-input" data-field="description" style="min-height:54px">${esc(node.description || "")}</textarea>
            </label>
            <label class="field-group">
              <span>文生图提示词 (T2I Prompt)</span>
              <textarea class="textarea node-input" data-field="t2i_prompt">${esc(node.t2i_prompt || "")}</textarea>
            </label>
            <label class="field-group">
              <span>图生图提示词 (I2I Prompt)</span>
              <textarea class="textarea node-input" data-field="i2i_prompt">${esc(node.i2i_prompt || "")}</textarea>
            </label>
            <label class="field-group">
              <span>图生视频提示词 (I2V Prompt)</span>
              <textarea class="textarea node-input" data-field="video_prompt">${esc(node.video_prompt || "")}</textarea>
            </label>
          </div>
        </div>
      </div>
    `;
  }

  function collectDesignsFromDOM(project) {
    const designs = (project.designs || []).map((d) => ({ ...d }));
    const byId = new Map(designs.map((d) => [d.id, d]));
    const root = getStep1Root();
    if (!root) return designs;

    root.querySelectorAll(".node-card").forEach((card) => {
      const id = card.dataset.nodeId;
      const target = byId.get(id);
      if (!target) return;
      card.querySelectorAll(".node-input").forEach((el) => {
        const f = el.dataset.field;
        if (f === "page_nums") {
          target.page_nums = el.value
            .split(/[,，\s]+/)
            .map((s) => parseInt(s, 10))
            .filter((n) => Number.isFinite(n) && n > 0);
        } else {
          target[f] = el.value;
        }
      });
    });
    return designs;
  }

  async function saveDesigns(project, silent = false) {
    const designs = collectDesignsFromDOM(project);
    await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs`, {
      method: "PUT",
      body: { designs },
    });
    await S().refreshProject(project.id);
    if (!silent) S().toast("设计节点配置已保存", "ok");
  }

  async function uploadPdfFile(project, file) {
    if (!file) return;
    if (!file.name.toLowerCase().endsWith(".pdf") && file.type !== "application/pdf") {
      S().toast("请上传有效的 PDF 文件", "warn");
      return;
    }
    const fd = new FormData();
    fd.append("file", file);
    S().toast("正在上传并渲染 PDF 页面，请稍候...", "info");
    try {
      await S().api(`/api/projects/${encodeURIComponent(project.id)}/pdf`, {
        method: "POST",
        body: fd,
      });
      S().toast("PDF 上传与页面解析完成", "ok");
      await S().refreshProject(project.id);
    } catch (err) {
      S().toast(err.message, "err");
    }
  }

  function initCropCanvas(canvas) {
    if (!canvas) return;
    const src = canvas.dataset.src;
    if (!src) return;
    const ctx = canvas.getContext("2d");
    const img = new Image();

    function draw() {
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      if (ui.cropRect) {
        const rx = ui.cropRect.x * canvas.width;
        const ry = ui.cropRect.y * canvas.height;
        const rw = ui.cropRect.w * canvas.width;
        const rh = ui.cropRect.h * canvas.height;
        ctx.fillStyle = "rgba(3, 7, 18, 0.45)";
        ctx.fillRect(0, 0, canvas.width, canvas.height);
        ctx.drawImage(img, rx, ry, rw, rh, rx, ry, rw, rh);
        ctx.strokeStyle = "#38bdf8";
        ctx.lineWidth = 2;
        ctx.strokeRect(rx, ry, rw, rh);
      }
    }

    img.onload = () => {
      canvas.width = img.naturalWidth || 1200;
      canvas.height = img.naturalHeight || 900;
      draw();
    };
    img.src = src;

    function normPoint(ev) {
      const rect = canvas.getBoundingClientRect();
      const x = Math.min(1, Math.max(0, (ev.clientX - rect.left) / Math.max(1, rect.width)));
      const y = Math.min(1, Math.max(0, (ev.clientY - rect.top) / Math.max(1, rect.height)));
      return { x, y };
    }

    canvas.onpointerdown = (ev) => {
      canvas.setPointerCapture(ev.pointerId);
      ui.dragging = true;
      ui.dragStart = normPoint(ev);
      ui.cropRect = { x: ui.dragStart.x, y: ui.dragStart.y, w: 0, h: 0 };
      draw();
    };
    canvas.onpointermove = (ev) => {
      if (!ui.dragging || !ui.dragStart) return;
      const pt = normPoint(ev);
      ui.cropRect = {
        x: Math.min(ui.dragStart.x, pt.x),
        y: Math.min(ui.dragStart.y, pt.y),
        w: Math.abs(pt.x - ui.dragStart.x),
        h: Math.abs(pt.y - ui.dragStart.y),
      };
      draw();
      const info = document.getElementById("crop-rect-info");
      if (info) {
        info.textContent = `选区: x=${(ui.cropRect.x * 100).toFixed(1)}%, y=${(ui.cropRect.y * 100).toFixed(1)}%, w=${(ui.cropRect.w * 100).toFixed(1)}%, h=${(ui.cropRect.h * 100).toFixed(1)}%`;
      }
    };
    canvas.onpointerup = () => {
      ui.dragging = false;
      const btn = document.getElementById("btn-confirm-crop");
      if (btn) btn.disabled = !ui.cropRect || ui.cropRect.w < 0.02 || ui.cropRect.h < 0.02;
    };
  }

  function bindStep1Events(project, pages, designs) {
    const root = getStep1Root();
    if (!root) return;

    const dropzone = root.querySelector("#pdf-dropzone");
    const fileInput = root.querySelector("#pdf-file-input");
    root.querySelector("#btn-pick-pdf")?.addEventListener("click", (e) => {
      e.stopPropagation();
      fileInput?.click();
    });
    dropzone?.addEventListener("click", () => fileInput?.click());
    dropzone?.addEventListener("dragover", (e) => {
      e.preventDefault();
      dropzone.classList.add("dragover");
    });
    dropzone?.addEventListener("dragleave", () => dropzone.classList.remove("dragover"));
    dropzone?.addEventListener("drop", (e) => {
      e.preventDefault();
      dropzone.classList.remove("dragover");
      const file = e.dataTransfer?.files?.[0];
      if (file) uploadPdfFile(project, file);
    });
    fileInput?.addEventListener("change", (e) => {
      const file = e.target.files?.[0];
      if (file) uploadPdfFile(project, file);
    });

    root.querySelectorAll(".pdf-page-thumb").forEach((el) => {
      el.addEventListener("click", () => {
        project.designs = collectDesignsFromDOM(project);
        ui.selectedPageNum = Number(el.dataset.page) || 1;
        render(project);
      });
    });

    root.querySelectorAll("[data-preview-url]").forEach((el) => {
      el.addEventListener("click", (e) => {
        e.stopPropagation();
        S().openLightbox(el.dataset.previewUrl, el.dataset.previewTitle || "预览");
      });
    });

    root.querySelector("#btn-run-analyze")?.addEventListener("click", async () => {
      const pageRange = root.querySelector("#analyze-page-range")?.value.trim() || "";
      const instruction = root.querySelector("#analyze-extra-prompt")?.value.trim() || "";
      try {
        const res = await S().api(`/api/projects/${encodeURIComponent(project.id)}/analyze`, {
          method: "POST",
          body: { page_range: pageRange, instruction },
        });
        const taskId = res.task_id || res.task?.id;
        ui.analyzingTaskId = taskId;
        ui.analyzeProgress = { progress: 5, detail: "已提交多模态解析任务..." };
        render(project);

        await S().pollTask(taskId, (t) => {
          ui.analyzeProgress = t;
          const lines = S().renderTaskProgressLines(t);
          const fill = root.querySelector(".task-inline-box .progress-fill");
          const spans = root.querySelectorAll(".task-inline-box .progress-meta span");
          if (fill) fill.style.width = `${lines.pct}%`;
          if (spans[0]) spans[0].textContent = lines.left;
          if (spans[1]) spans[1].textContent = lines.right;
        });
        S().toast("多模态深度解析完成，已生成设计节点", "ok");
      } catch (err) {
        S().toast(err.message, "err");
      } finally {
        ui.analyzingTaskId = "";
        ui.analyzeProgress = null;
        await S().refreshProject(project.id);
      }
    });

    root.querySelector("#btn-add-node")?.addEventListener("click", async () => {
      const nextList = collectDesignsFromDOM(project);
      nextList.push({
        id: `node_${Date.now().toString(36)}`,
        kind: "detail",
        title: `新增局部设计 ${nextList.length + 1}`,
        subtitle: "局部节点",
        description: "",
        page_nums: pages.length ? [ui.selectedPageNum] : [],
        order: nextList.length,
        t2i_prompt: "",
        i2i_prompt: "",
        video_prompt: "",
        default_caption: "",
      });
      await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs`, {
        method: "PUT",
        body: { designs: nextList },
      });
      S().toast("已新增局部设计节点", "ok");
      await S().refreshProject(project.id);
    });

    root.querySelectorAll(".btn-del-node").forEach((btn) => {
      btn.addEventListener("click", async () => {
        const nodeId = btn.dataset.nodeId;
        const nextList = collectDesignsFromDOM(project).filter((d) => d.id !== nodeId);
        await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs`, {
          method: "PUT",
          body: { designs: nextList },
        });
        if (ui.cropNodeId === nodeId) ui.cropNodeId = "";
        S().toast("已删除节点", "info");
        await S().refreshProject(project.id);
      });
    });

    root.querySelectorAll(".btn-open-crop").forEach((btn) => {
      btn.addEventListener("click", () => {
        project.designs = collectDesignsFromDOM(project);
        const nodeId = btn.dataset.nodeId;
        const node = (project.designs || []).find((d) => d.id === nodeId);
        if (node?.page_nums?.length) ui.selectedPageNum = node.page_nums[0];
        ui.cropNodeId = nodeId;
        ui.cropRect = null;
        render(project);
      });
    });

    root.querySelector("#crop-page-select")?.addEventListener("change", (e) => {
      ui.selectedPageNum = Number(e.target.value) || 1;
      ui.cropRect = null;
      render(project);
    });
    root.querySelector("#btn-cancel-crop")?.addEventListener("click", () => {
      ui.cropNodeId = "";
      ui.cropRect = null;
      render(project);
    });
    root.querySelector("#btn-confirm-crop")?.addEventListener("click", async () => {
      if (!ui.cropNodeId || !ui.cropRect) return;
      try {
        await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs/${encodeURIComponent(ui.cropNodeId)}/crop`, {
          method: "POST",
          body: { page_num: ui.selectedPageNum, ...ui.cropRect },
        });
        S().toast("已裁切并设置为节点参考图", "ok");
        ui.cropNodeId = "";
        ui.cropRect = null;
        await S().refreshProject(project.id);
      } catch (err) {
        S().toast(err.message, "err");
      }
    });

    root.querySelectorAll(".input-upload-ref").forEach((inp) => {
      inp.addEventListener("change", async (e) => {
        const file = e.target.files?.[0];
        const nodeId = inp.dataset.nodeId;
        if (!file || !nodeId) return;
        const fd = new FormData();
        fd.append("file", file);
        try {
          await S().api(`/api/projects/${encodeURIComponent(project.id)}/designs/${encodeURIComponent(nodeId)}/upload-ref`, {
            method: "POST",
            body: fd,
          });
          S().toast("自定义参考图已上传", "ok");
          await S().refreshProject(project.id);
        } catch (err) {
          S().toast(err.message, "err");
        }
      });
    });

    root.querySelector("#btn-save-nodes")?.addEventListener("click", () => saveDesigns(project));
    root.querySelector("#btn-goto-step2")?.addEventListener("click", async () => {
      await saveDesigns(project, true);
      S().switchStep(2);
    });

    const cropCanvas = root.querySelector("#pdf-crop-canvas");
    if (cropCanvas) initCropCanvas(cropCanvas);
  }

  window.STUDIO.pdfView = { render };
})();

