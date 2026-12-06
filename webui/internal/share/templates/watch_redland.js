(function () {
  const video = document.getElementById("player");
  const chaps = Array.from(document.querySelectorAll(".chap"));
  const nowEl = document.getElementById("nowPlaying");
  const audioEls = [];
  let allShots = [], filteredShots = [], activeIdx = -1;

  const fmtTime = (sec) => {
    const s = Math.max(0, Math.round(sec || 0));
    return String(Math.floor(s / 60)).padStart(2, "0") + ":" + String(s % 60).padStart(2, "0");
  };
  const pauseAllAudio = (except) => audioEls.forEach((a) => { if (a !== except && !a.paused) a.pause(); });

  chaps.forEach((btn) => btn.addEventListener("click", () => {
    video.currentTime = Number(btn.dataset.sec || 0);
    video.play().catch(() => {});
  }));
  video.addEventListener("play", () => pauseAllAudio(null));
  video.addEventListener("timeupdate", () => {
    const t = video.currentTime || 0;
    let cur = chaps[0];
    for (const c of chaps) if (t >= Number(c.dataset.sec || 0) - 0.5) cur = c;
    chaps.forEach((c) => c.classList.toggle("on", c === cur));
    if (cur) nowEl.textContent = "当前章节：" + cur.children[1].textContent;
  });
  document.querySelectorAll("#speedBox button").forEach((b) => b.addEventListener("click", () => {
    video.playbackRate = Number(b.dataset.rate || 1);
    document.querySelectorAll("#speedBox button").forEach((x) => x.classList.toggle("active", x === b));
  }));

  const copyBtn = document.getElementById("copyBtn");
  copyBtn.addEventListener("click", async () => {
    try { await navigator.clipboard.writeText(location.href); copyBtn.textContent = "已复制播放页地址"; }
    catch { copyBtn.textContent = "请复制地址栏链接"; }
    setTimeout(() => { copyBtn.textContent = "复制分享链接"; }, 2200);
  });

  function renderMusic(tracks) {
    const box = document.getElementById("musicGrid");
    box.replaceChildren();
    tracks.forEach((tr) => {
      const card = document.createElement("div");
      card.className = "m-card";
      card.innerHTML = `<div class="m-card-top"><div><div class="m-title"></div><div class="m-sub"></div></div><span class="badge"></span></div>`;
      card.querySelector(".m-title").textContent = tr.title;
      card.querySelector(".m-sub").textContent = tr.desc;
      card.querySelector(".badge").textContent = `${tr.act_label} · ${fmtTime(tr.duration_s)}`;

      const aud = document.createElement("audio");
      aud.controls = true;
      aud.preload = "none";
      aud.src = "/watch/redland/music/" + tr.file;
      aud.addEventListener("play", () => { if (!video.paused) video.pause(); pauseAllAudio(aud); });
      audioEls.push(aud);
      card.appendChild(aud);

      const foot = document.createElement("div");
      foot.className = "m-foot";
      const dl = document.createElement("a");
      dl.className = "btn";
      dl.href = `/watch/redland/music/${tr.file}?download=1`;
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
        card.appendChild(foot);
        card.appendChild(lbox);
      } else {
        const tag = document.createElement("span");
        tag.className = "muted-sm";
        tag.textContent = "YuE2-3B 纯器乐原声";
        foot.appendChild(tag);
        card.appendChild(foot);
      }
      box.appendChild(card);
    });
  }

  function renderShots(mode) {
    filteredShots = allShots.filter((s) => {
      if (mode === "all") return true;
      if (mode === "dialogue") return s.has_dialogue;
      if (mode === "narration") return Boolean(s.narration);
      return mode === "act" + s.act;
    });
    document.getElementById("shotCounter").textContent = `当前显示 ${filteredShots.length} / ${allShots.length} 镜 · 点击卡片可放大查看脚本与跳转正片`;
    const grid = document.getElementById("shotGrid");
    grid.replaceChildren();
    filteredShots.forEach((s, idx) => {
      const card = document.createElement("article");
      card.className = "s-card";
      card.innerHTML = `<div class="s-thumb"><img loading="lazy"><span class="s-id"></span><span class="s-badge"></span></div><div class="s-body"><div class="s-sum"></div><div class="s-line"></div></div>`;
      const img = card.querySelector("img");
      img.src = s.thumb_url;
      img.alt = `${s.id} 关键帧`;
      card.querySelector(".s-id").textContent = `${s.id.toUpperCase()} · ${fmtTime(s.start_s)}`;
      const badge = card.querySelector(".s-badge");
      if (s.has_dialogue) badge.textContent = "对口型台词";
      else if (s.narration) { badge.textContent = "女主旁白"; badge.style.background = "rgba(85,120,165,.88)"; }
      else badge.hidden = true;
      card.querySelector(".s-sum").textContent = s.summary_zh || s.act_title;
      const lineEl = card.querySelector(".s-line");
      if (s.dialogue) lineEl.textContent = `「${s.dialogue}」`;
      else if (s.narration) lineEl.textContent = s.narration;
      else lineEl.hidden = true;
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
    document.getElementById("mMetaTop").textContent = `${s.id.toUpperCase()} · ${fmtTime(s.start_s)} – ${fmtTime(s.end_s)} (${s.dur_s}s)`;
    document.getElementById("mTitle").textContent = s.act_title;
    const tags = document.getElementById("mTags");
    tags.replaceChildren();
    (s.wardrobe_tags.length ? s.wardrobe_tags : ["空镜 / 群像风光"]).forEach((t) => {
      const sp = document.createElement("span"); sp.className = "badge"; sp.textContent = t; tags.appendChild(sp);
    });
    document.getElementById("mSummary").textContent = s.summary_zh;
    const sw = document.getElementById("mSpeechWrap");
    if (s.dialogue) {
      sw.hidden = false;
      document.getElementById("mSpeechLabel").textContent = `角色对口型台词（${s.speaker || "角色"}）`;
      document.getElementById("mSpeechText").textContent = s.dialogue;
    } else if (s.narration) {
      sw.hidden = false;
      document.getElementById("mSpeechLabel").textContent = "女主第一人称旁白";
      document.getElementById("mSpeechText").textContent = s.narration;
    } else sw.hidden = true;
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

  function makeCell(txt, cls) {
    const td = document.createElement("td");
    if (cls) td.className = cls;
    td.textContent = txt;
    return td;
  }

  function makeNumCell(n) {
    const td = document.createElement("td");
    td.className = "num";
    const d1 = document.createElement("div"); d1.className = "tok-main"; d1.textContent = fmtTok(n);
    const d2 = document.createElement("div"); d2.className = "tok-sub"; d2.textContent = fmtExact(n);
    td.append(d1, d2);
    return td;
  }

  function renderTokenStats(ts) {
    const sec = document.getElementById("tokenStatsSection");
    if (!ts || !ts.summary || !Array.isArray(ts.models)) { if (sec) sec.hidden = true; return; }
    const sum = ts.summary;
    document.getElementById("tokenStatsMeta").textContent = `统计窗口：${ts.window_cst || "-"} · 更新于 ${ts.generated_at || "-"}`;

    const kpiGrid = document.getElementById("tokenKpiGrid");
    kpiGrid.replaceChildren();
    const kpis = [
      { cls: "kpi-card highlight", lbl: "全链路总计 Token 用量", val: fmtTok(sum.grand_total_tokens), sub: `${fmtExact(sum.grand_total_tokens)} tokens (7 大模型)` },
      { cls: "kpi-card", lbl: "Gemini 4 Neon（Antigravity 编码）", val: fmtTok(sum.antigravity_total_tokens), sub: `占总用量 ${(sum.antigravity_total_tokens * 100 / sum.grand_total_tokens).toFixed(2)}%` },
      { cls: "kpi-card", lbl: "本服务器 6 大模型小计", val: fmtTok(sum.server_total_tokens), sub: `${fmtExact(sum.server_total_tokens)} tokens (${(sum.server_total_tokens * 100 / sum.grand_total_tokens).toFixed(2)}%)` },
      { cls: "kpi-card", lbl: "模型总调用与服务器计算时长", val: `${fmtExact(sum.total_calls)} 次`, sub: `本地 NPU/CPU 累计 ${fmtCompute(sum.server_compute_s)}` },
    ];
    kpis.forEach((k) => {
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
    ftr.append(makeCell("总计（本服务器 6 模型 + Gemini 4 Neon）"), makeCell("云地协同"), makeCell(`${fmtExact(sum.total_calls)} 次`, "num"), makeNumCell(sumIn), makeNumCell(sumOut), makeNumCell(sum.grand_total_tokens), makeCell("100.00%"), makeCell(`本地 ${fmtCompute(sum.server_compute_s)}`));
    tfoot.appendChild(ftr);

    const notes = document.getElementById("tokenNotes");
    notes.replaceChildren();
    (ts.methodology || []).forEach((txt, i) => {
      const p = document.createElement("p"); p.textContent = `口径 ${i + 1}：${txt}`; notes.appendChild(p);
    });
    if (ts.auxiliary_note) {
      const p = document.createElement("p"); p.textContent = `补充说明：${ts.auxiliary_note}`; notes.appendChild(p);
    }
  }

  fetch("/watch/redland/manifest.json").then((r) => r.json()).then((d) => {
    allShots = d.shots || [];
    renderMusic(d.music || []);
    renderShots("all");
    renderTokenStats(d.token_stats);
  }).catch(() => { document.getElementById("shotCounter").textContent = "档案清单加载失败，请刷新重试"; });
})();
