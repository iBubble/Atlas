(function () {
  const video = document.getElementById("player");
  const videoSource = document.getElementById("videoSource");
  const dlMainBtn = document.getElementById("dlMainBtn");
  const ratioHint = document.getElementById("ratioHint");
  const chapList = document.getElementById("chapList");
  const nowEl = document.getElementById("nowPlaying");
  const audioEls = [];
  let allShots = [], filteredShots = [], activeIdx = -1, sections = [];

  const fmtTime = (sec) => {
    const s = Math.max(0, Math.round(sec || 0));
    return String(Math.floor(s / 60)).padStart(2, "0") + ":" + String(s % 60).padStart(2, "0");
  };
  const pauseAllAudio = (except) => audioEls.forEach((a) => { if (a !== except && !a.paused) a.pause(); });

  document.querySelectorAll("#ratioTabs button").forEach((btn) => btn.addEventListener("click", () => {
    const r = btn.dataset.ratio || "9x16";
    const curT = video.currentTime || 0;
    const wasPaused = video.paused;
    document.querySelectorAll("#ratioTabs button").forEach((b) => b.classList.toggle("active", b === btn));
    if (r === "1x1") {
      videoSource.src = "/watch/looking-at-you/video_1x1.mp4";
      dlMainBtn.href = "/watch/looking-at-you/video_1x1.mp4?download=1";
      dlMainBtn.download = "我看着你_MTV_1x1方形完整版.mp4";
      ratioHint.textContent = "1:1 电影原版构图 · 1080×1080";
    } else {
      videoSource.src = "/watch/looking-at-you/video_9x16.mp4";
      dlMainBtn.href = "/watch/looking-at-you/video_9x16.mp4?download=1";
      dlMainBtn.download = "我看着你_MTV_9x16竖版完整版.mp4";
      ratioHint.textContent = "主画面居中 + 同色霓虹/暖黄光晕延伸 · 1080×1920";
    }
    video.load();
    video.addEventListener("loadedmetadata", function onMeta() {
      video.removeEventListener("loadedmetadata", onMeta);
      try { video.currentTime = Math.min(curT, video.duration || curT); } catch {}
      if (!wasPaused) video.play().catch(() => {});
    });
  }));

  video.addEventListener("play", () => pauseAllAudio(null));
  video.addEventListener("timeupdate", () => {
    const t = video.currentTime || 0;
    const btns = Array.from(chapList.querySelectorAll(".chap"));
    let cur = btns[0];
    for (const c of btns) if (t >= Number(c.dataset.sec || 0) - 0.35) cur = c;
    btns.forEach((c) => c.classList.toggle("on", c === cur));
    if (cur) nowEl.textContent = "当前段落：" + cur.dataset.label;
  });

  document.querySelectorAll("#speedBox button").forEach((b) => b.addEventListener("click", () => {
    video.playbackRate = Number(b.dataset.rate || 1);
    document.querySelectorAll("#speedBox button").forEach((x) => x.classList.toggle("active", x === b));
  }));

  const copyBtn = document.getElementById("copyBtn");
  copyBtn.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(location.href); copyBtn.textContent = "已复制播放页链接"; }
    catch { copyBtn.textContent = "请复制地址栏链接"; }
    setTimeout(() => { copyBtn.textContent = "复制分享链接"; }, 2200);
  });

  function renderChapters(secs) {
    sections = secs || [];
    chapList.replaceChildren();
    sections.forEach((s, idx) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "chap" + (idx === 0 ? " on" : "");
      btn.dataset.sec = s.sec;
      btn.dataset.label = s.label;
      btn.innerHTML = `<span class="tm"></span><span></span>`;
      btn.children[0].textContent = fmtTime(s.sec);
      btn.children[1].textContent = s.label;
      btn.addEventListener("click", () => {
        video.currentTime = Number(s.sec || 0);
        video.play().catch(() => {});
      });
      chapList.appendChild(btn);
    });
  }

  function renderRefs(refs) {
    const box = document.getElementById("refsGrid");
    box.replaceChildren();
    (refs || []).forEach((r) => {
      const card = document.createElement("div");
      card.className = "ref-card";
      card.innerHTML = `<img><div><div class="m-title"></div><div class="m-sub"></div></div>`;
      card.querySelector("img").src = r.thumb_url;
      card.querySelector("img").alt = r.name;
      card.querySelector(".m-title").textContent = r.name;
      card.querySelector(".m-sub").textContent = r.desc;
      card.addEventListener("click", () => {
        document.getElementById("mImg").src = r.full_url;
        document.getElementById("mMetaTop").textContent = "人物一致性定妆参考";
        document.getElementById("mTitle").textContent = r.name;
        document.getElementById("mTags").replaceChildren();
        document.getElementById("mSummary").textContent = r.desc + "。全片所有该角色出场镜头均通过 Qwen-Image-Edit-2511 严格引用此基准照，保障跨镜面容与服装一致。";
        document.getElementById("mCamera").textContent = "基准定妆照（非特定时码）";
        document.getElementById("mKfPrompt").textContent = "-";
        document.getElementById("mVidPrompt").textContent = "-";
        document.getElementById("mPrev").disabled = true;
        document.getElementById("mNext").disabled = true;
        document.getElementById("shotModal").hidden = false;
      });
      box.appendChild(card);
    });
  }
  function renderMusic(tracks) {
    const box = document.getElementById("musicGrid");
    box.replaceChildren();
    tracks.forEach((tr) => {
      const card = document.createElement("div");
      card.className = "m-card";
      card.innerHTML = `<div class="m-card-top"><div><div class="m-title"></div><div class="m-sub"></div></div><span class="badge"></span></div>`;
      card.querySelector(".m-title").textContent = tr.title;
      card.querySelector(".m-sub").textContent = tr.desc;
      card.querySelector(".badge").textContent = tr.badge || fmtTime(tr.duration_s);

      const aud = document.createElement("audio");
      aud.controls = true;
      aud.preload = "none";
      aud.src = "/watch/looking-at-you/music/" + tr.file;
      aud.addEventListener("play", () => { if (!video.paused) video.pause(); pauseAllAudio(aud); });
      audioEls.push(aud);
      card.appendChild(aud);

      const foot = document.createElement("div");
      foot.className = "m-foot";
      const dl = document.createElement("a");
      dl.className = "btn";
      dl.href = `/watch/looking-at-you/music/${tr.file}?download=1`;
      dl.download = tr.file;
      dl.textContent = "⬇ 下载 MP3";
      foot.appendChild(dl);

      if (tr.lyrics) {
        const lbtn = document.createElement("button");
        lbtn.type = "button";
        lbtn.className = "btn";
        lbtn.textContent = "查看歌词";
        const lbox = document.createElement("div");
        lbox.className = "lyrics-box";
        lbox.hidden = true;
        lbox.textContent = tr.lyrics;
        lbtn.addEventListener("click", () => { lbox.hidden = !lbox.hidden; lbtn.textContent = lbox.hidden ? "查看歌词" : "收起歌词"; });
        foot.appendChild(lbtn);
        card.append(foot, lbox);
      } else {
        const tag = document.createElement("span");
        tag.className = "muted-sm";
        tag.textContent = "纯器乐炫技独奏";
        foot.appendChild(tag);
        card.appendChild(foot);
      }
      box.appendChild(card);
    });
  }

  function renderShots(mode) {
    filteredShots = allShots.filter((s) => mode === "all" || s.category === mode);
    document.getElementById("shotCounter").textContent = `当前显示 ${filteredShots.length} / ${allShots.length} 镜 · 点击卡片可放大查看脚本与跳转正片`;
    const grid = document.getElementById("shotGrid");
    grid.replaceChildren();
    filteredShots.forEach((s, idx) => {
      const card = document.createElement("article");
      card.className = "s-card";
      card.innerHTML = `<div class="s-thumb"><img loading="lazy"><span class="s-id"></span><span class="s-badge"></span></div><div class="s-body"><div class="s-sum"></div><div class="s-cam"></div></div>`;
      const img = card.querySelector("img");
      img.src = s.thumb_url;
      img.alt = `${s.id} 关键帧`;
      card.querySelector(".s-id").textContent = `${s.id.toUpperCase()} · ${fmtTime(s.start_s)}`;
      card.querySelector(".s-badge").textContent = s.section;
      card.querySelector(".s-sum").textContent = s.summary_zh;
      card.querySelector(".s-cam").textContent = `${s.camera_zh} · ${s.dur_s}s`;
      card.addEventListener("click", () => openModal(idx));
      grid.appendChild(card);
    });
  }

  const modal = document.getElementById("shotModal");
  function openModal(idx) {
    if (idx < 0 || idx >= filteredShots.length) return;
    activeIdx = idx;
    const s = filteredShots[idx];
    document.getElementById("mImg").src = s.full_url;
    document.getElementById("mMetaTop").textContent = `第 ${s.shot_num} 镜 (${s.id.toUpperCase()}) · ${s.start_s.toFixed(2)}s – ${s.end_s.toFixed(2)}s (${s.dur_s}s)`;
    document.getElementById("mTitle").textContent = `${s.section} · ${s.camera_zh}`;
    const tags = document.getElementById("mTags");
    tags.replaceChildren();
    [`色调:${s.tone}`, s.trans_in === "dissolve" ? "溶解转场" : "硬切", "无克隆脸/无穿模/无乱码已检"].forEach((t) => {
      const sp = document.createElement("span"); sp.className = "badge"; sp.textContent = t; tags.appendChild(sp);
    });
    document.getElementById("mSummary").textContent = s.summary_zh;
    document.getElementById("mCamera").textContent = `${s.camera_zh}（成片起止 ${s.start_s.toFixed(2)}s - ${s.end_s.toFixed(2)}s）`;
    document.getElementById("mKfPrompt").textContent = s.kf_prompt || "-";
    document.getElementById("mVidPrompt").textContent = s.vid_prompt || "-";
    document.getElementById("mPrev").disabled = idx <= 0;
    document.getElementById("mNext").disabled = idx >= filteredShots.length - 1;
    modal.hidden = false;
  }

  document.getElementById("modalCloseBtn").addEventListener("click", () => { modal.hidden = true; });
  document.getElementById("modalCloseBg").addEventListener("click", () => { modal.hidden = true; });
  document.getElementById("mPrev").addEventListener("click", () => openModal(activeIdx - 1));
  document.getElementById("mNext").addEventListener("click", () => openModal(activeIdx + 1));
  document.getElementById("mJump").addEventListener("click", () => {
    const s = filteredShots[activeIdx];
    modal.hidden = true;
    if (!s) return;
    video.currentTime = s.start_s;
    video.scrollIntoView({ behavior: "smooth", block: "center" });
    video.play().catch(() => {});
  });
  window.addEventListener("keydown", (e) => {
    if (modal.hidden) return;
    if (e.key === "Escape") modal.hidden = true;
    else if (e.key === "ArrowLeft" && activeIdx > 0) openModal(activeIdx - 1);
    else if (e.key === "ArrowRight" && activeIdx < filteredShots.length - 1) openModal(activeIdx + 1);
  });
  document.querySelectorAll("#shotFilters button").forEach((b) => b.addEventListener("click", () => {
    document.querySelectorAll("#shotFilters button").forEach((x) => x.classList.toggle("active", x === b));
    renderShots(b.dataset.filter || "all");
  }));
  const fmtTok = (n) => {
    const v = Number(n || 0);
    if (v >= 1e6) return (v / 1e6).toFixed(2) + "M";
    if (v >= 1e3) return (v / 1e3).toFixed(1) + "K";
    return String(v);
  };
  const fmtExact = (n) => Number(n || 0).toLocaleString("en-US");
  const fmtCompute = (sec) => {
    const s = Math.round(Number(sec || 0));
    if (s <= 0) return "云端代理轮次";
    const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60);
    return h > 0 ? `${h}h ${String(m).padStart(2, "0")}m` : `${m}m ${s % 60}s`;
  };
  const makeCell = (txt, cls) => { const td = document.createElement("td"); if (cls) td.className = cls; td.textContent = txt; return td; };
  const makeNumCell = (n) => {
    const td = document.createElement("td"); td.className = "num";
    const d1 = document.createElement("div"); d1.className = "tok-main"; d1.textContent = fmtTok(n);
    const d2 = document.createElement("div"); d2.className = "tok-sub"; d2.textContent = fmtExact(n);
    td.append(d1, d2); return td;
  };

  function renderTokenStats(ts) {
    const sec = document.getElementById("tokenStatsSection");
    if (!ts || !ts.summary || !Array.isArray(ts.models)) { if (sec) sec.hidden = true; return; }
    const sum = ts.summary;
    document.getElementById("tokenStatsMeta").textContent = `实测统计更新于 ${ts.generated_at || "-"}`;
    const kpiGrid = document.getElementById("tokenKpiGrid");
    kpiGrid.replaceChildren();
    const gTot = Math.max(1, sum.grand_total_tokens);
    [
      { cls: "kpi-card highlight", lbl: "全链路总计 Token 用量", val: fmtTok(sum.grand_total_tokens), sub: `${fmtExact(sum.grand_total_tokens)} tokens (全栈协同)` },
      { cls: "kpi-card", lbl: "Gemini 4 Neon（Antigravity 编码）", val: fmtTok(sum.antigravity_total_tokens), sub: `${fmtExact(sum.antigravity_total_tokens)} (${(sum.antigravity_total_tokens * 100 / gTot).toFixed(2)}%)` },
      { cls: "kpi-card", lbl: "本服务器大模型总计", val: fmtTok(sum.server_total_tokens), sub: `${fmtExact(sum.server_total_tokens)} (${(sum.server_total_tokens * 100 / gTot).toFixed(2)}%)` },
      { cls: "kpi-card", lbl: "全链路模型调用 & 服务器计算时长", val: `${fmtExact(sum.total_calls)} 次`, sub: `本地 NPU/CPU 累计 ${fmtCompute(sum.server_compute_s)}` },
    ].forEach((k) => {
      const c = document.createElement("div"); c.className = k.cls;
      const l = document.createElement("div"); l.className = "kpi-label"; l.textContent = k.lbl;
      const v = document.createElement("div"); v.className = "kpi-val"; v.textContent = k.val;
      const s = document.createElement("div"); s.className = "kpi-sub"; s.textContent = k.sub;
      c.append(l, v, s); kpiGrid.appendChild(c);
    });

    const tbody = document.getElementById("tokenTableBody");
    tbody.replaceChildren();
    let sumIn = 0, sumOut = 0;
    ts.models.forEach((m) => {
      sumIn += Number(m.input_tokens || 0); sumOut += Number(m.output_tokens || 0);
      const tr = document.createElement("tr");
      const tdName = document.createElement("td");
      const nEl = document.createElement("div"); nEl.className = "tok-name"; nEl.textContent = m.name;
      const rEl = document.createElement("div"); rEl.className = "tok-role"; rEl.textContent = m.role;
      const sEl = document.createElement("span"); sEl.className = "tok-src"; sEl.textContent = m.source_tag;
      tdName.append(nEl, rEl, sEl);

      const tdShare = document.createElement("td"); tdShare.className = "share-cell";
      const pctTxt = document.createElement("div"); pctTxt.textContent = `${Number(m.share_pct || 0).toFixed(2)}%`;
      const bar = document.createElement("div"); bar.className = "share-bar";
      const fill = document.createElement("div"); fill.className = "share-fill";
      fill.style.width = `${Math.max(1.5, Math.min(100, Number(m.share_pct || 0)))}%`;
      bar.appendChild(fill); tdShare.append(pctTxt, bar);

      const tdOut = document.createElement("td");
      const t1 = document.createElement("div"); t1.textContent = fmtCompute(m.compute_s);
      const t2 = document.createElement("div"); t2.className = "tok-sub"; t2.textContent = m.output_desc || "-";
      tdOut.append(t1, t2);

      tr.append(tdName, makeCell(m.hardware), makeCell(`${fmtExact(m.calls)} 次`, "num"), makeNumCell(m.input_tokens), makeNumCell(m.output_tokens), makeNumCell(m.total_tokens), tdShare, tdOut);
      tbody.appendChild(tr);
    });

    const tfoot = document.getElementById("tokenTableFoot");
    tfoot.replaceChildren();
    const ftr = document.createElement("tr");
    ftr.append(makeCell("总计（本服务器各大模型 + Gemini 4 Neon）"), makeCell("云地协同"), makeCell(`${fmtExact(sum.total_calls)} 次`, "num"), makeNumCell(sumIn), makeNumCell(sumOut), makeNumCell(sum.grand_total_tokens), makeCell("100.00%"), makeCell(`本地 ${fmtCompute(sum.server_compute_s)}`));
    tfoot.appendChild(ftr);

    const notes = document.getElementById("tokenNotes");
    notes.replaceChildren();
    (ts.methodology || []).forEach((txt, i) => {
      const p = document.createElement("p"); p.textContent = `口径 ${i + 1}：${txt}`; notes.appendChild(p);
    });
  }

  fetch("/watch/looking-at-you/manifest.json").then((r) => r.json()).then((d) => {
    allShots = d.shots || [];
    renderChapters(d.sections || []);
    renderMusic(d.music || []);
    renderRefs(d.references || []);
    renderShots("all");
    renderTokenStats(d.token_stats);
  }).catch(() => { document.getElementById("shotCounter").textContent = "档案加载失败，请刷新重试"; });
})();
