(() => {
  const { $, esc, toast, apiFetch, state } = window.SRVOR;

  const API_TABS = [
    { id: "llm", title: "多模态对话", sub: "Qwen3.8-27B", modelIds: ["llm"], includeProxy: false },
    { id: "image", title: "图像模型", sub: "文生图 · 图生图 · 4K 精绘", modelIds: ["t2i", "i2i", "image"], includeProxy: false },
    { id: "video", title: "音视频与统一代理", sub: "MiniMax-H3 · WebUI 代理", modelIds: ["video"], includeProxy: true },
  ];

  function resolveInitialTab() {
    const raw = new URLSearchParams(window.location.search).get("tab");
    return API_TABS.some(t => t.id === raw) ? raw : API_TABS[0].id;
  }

  const ui = {
    data: null,
    activeTab: resolveInitialTab(),
    hostMode: "current",
    reveal: { llm: false, t2i: false, i2i: false, image: false, video: false, webui: false },
    editingTarget: null,
    editDraft: "",
    editError: "",
    savingTarget: null,
    langByCard: { llm: "curl", t2i: "curl", i2i: "curl", image: "curl", video: "curl", webui: "curl" },
    openExamples: { llm: true, t2i: true, i2i: true, image: true, video: true, webui: true },
  };

  function currentHost() {
    return ui.hostMode === "local" ? "127.0.0.1" : (window.location.hostname || "127.0.0.1");
  }

  function buildOrigin(port) {
    const host = currentHost();
    const proto = (ui.hostMode === "current" && window.location.protocol === "https:") ? "https:" : "http:";
    const fmt = host.includes(":") && !host.startsWith("[") ? `[${host}]` : host;
    return `${proto}//${fmt}:${port}`;
  }

  function maskSecret(secret) {
    const s = String(secret || "");
    if (!s) return "未配置";
    if (s.length <= 8) return "•".repeat(Math.max(6, s.length));
    return `${s.slice(0, 6)}••••••${s.slice(-4)}`;
  }

  async function copyText(text, label) {
    const value = String(text ?? "");
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(value);
      } else {
        const ta = document.createElement("textarea");
        ta.value = value;
        ta.setAttribute("readonly", "");
        ta.style.position = "fixed";
        ta.style.top = "-9999px";
        document.body.appendChild(ta);
        ta.select();
        const ok = document.execCommand("copy");
        document.body.removeChild(ta);
        if (!ok) throw new Error("浏览器拒绝写入剪贴板");
      }
      toast(`已复制${label ? "：" + label : ""}`, "ok");
    } catch (err) {
      toast("复制失败：" + err.message, "err");
    }
  }

  function liveServiceID(modelId) {
    if (modelId === "t2i") return "z_image";
    if (modelId === "i2i") return "qwen_edit";
    return modelId;
  }

  function resolveLiveModel(model) {
    const live = (state.services && state.services[liveServiceID(model.id)]) || null;
    const online = live ? !!live.online : !!model.online;
    const st = (live && live.state) || model.state || "deploying";
    const latency = live && live.online ? live.latency_ms : model.latency_ms;
    const detected = (live && Array.isArray(live.models) && live.models.length)
      ? live.models : (Array.isArray(model.detected_models) ? model.detected_models : []);
    return {
      online,
      state: st,
      latency,
      activeModelId: detected[0] || model.default_model || model.name,
      isDetected: detected.length > 0,
      error: (live && live.error) || model.error || "",
    };
  }

  function buildModelSnippet(model, lang, info, revealPlain) {
    const gwURL = `${buildOrigin(model.gateway_port || 29104)}${model.gateway_base_path}`;
    const modelId = info.activeModelId;
    const keyVal = revealPlain ? (model.api_key || "") : maskSecret(model.api_key);

    if (model.id === "llm") {
      if (lang === "python") {
        return `from openai import OpenAI

client = OpenAI(base_url="${gwURL}", api_key="${keyVal}")

resp = client.chat.completions.create(
    model="${modelId}",
    messages=[{"role": "user", "content": "你好，请简要介绍你的能力。"}],
    temperature=0.7,
    stream=True,
)
for chunk in resp:
    delta = chunk.choices[0].delta.content
    if delta:
        print(delta, end="", flush=True)`;
      }
      return `curl -sS -N ${gwURL}/chat/completions \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${keyVal}" \\
  -d '{
    "model": "${modelId}",
    "messages": [{"role": "user", "content": "你好，请简要介绍你的能力。"}],
    "stream": true
  }'`;
    }

    if (model.id === "t2i") {
      if (lang === "python") {
        return `import base64
from openai import OpenAI

client = OpenAI(base_url="${gwURL}", api_key="${keyVal}")

# Z-Image-Turbo 缺省会自动注入 num_inference_steps=9, guidance_scale=0.0
resp = client.images.generate(
    model="${modelId}",
    prompt="杭州西湖断桥残雪，清晨薄雾与金色朝霞，电影级写实摄影",
    size="1024x1024",
    response_format="b64_json",
    extra_body={"num_inference_steps": 9, "guidance_scale": 0.0, "output_format": "png"},
)
open("zimg_out.png", "wb").write(base64.b64decode(resp.data[0].b64_json))`;
      }
      return `# Z-Image-Turbo 原生中文极速文生图（默认 9 步、guidance_scale=0.0，约 4 秒出图）
curl -sS ${gwURL}/images/generations \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${keyVal}" \\
  -d '{"model":"${modelId}","prompt":"杭州西湖断桥残雪，清晨薄雾与金色朝霞","size":"1024x1024","num_inference_steps":9,"guidance_scale":0.0,"response_format":"b64_json"}'`;
    }

    if (model.id === "i2i") {
      if (lang === "python") {
        return `import base64, requests

resp = requests.post(
    "${gwURL}/images/edits",
    headers={"Authorization": "Bearer ${keyVal}"},
    data={"model": "${modelId}", "prompt": "保留人物主体，将背景替换为黄昏暖光海滩", "response_format": "b64_json"},
    files=[("image", ("ref1.png", open("ref1.png", "rb"), "image/png"))],
    timeout=300,
)
resp.raise_for_status()
open("qedit_out.png", "wb").write(base64.b64decode(resp.json()["data"][0]["b64_json"]))`;
      }
      return `# Qwen-Image-Edit-2511 常驻图生图（支持 1~4 张参考图 multipart/form-data）
curl -sS ${gwURL}/images/edits \\
  -H "Authorization: Bearer ${keyVal}" \\
  -F "model=${modelId}" \\
  -F "prompt=保留人物主体，将背景替换为黄昏暖光海滩" \\
  -F "response_format=b64_json" \\
  -F "image=@ref1.png"`;
    }

    if (model.id === "image") {
      if (lang === "python") {
        return `import base64
from openai import OpenAI

client = OpenAI(base_url="${gwURL}", api_key="${keyVal}")

# 注意：省略 negative_prompt 及非 1.0 的 guidance_scale
resp = client.images.generate(
    model="${modelId}",
    prompt="现代玻璃幕墙科技园区，黄昏暖光，超精细建筑摄影细节",
    size="1024x1024",
    response_format="b64_json",
    extra_body={"output_format": "png"},
)
open("output.png", "wb").write(base64.b64decode(resp.data[0].b64_json))`;
      }
      return `# 文生图（省略 negative_prompt 及非 1.0 的 guidance_scale）
curl -sS ${gwURL}/images/generations \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer ${keyVal}" \\
  -d '{"model":"${modelId}","prompt":"现代玻璃幕墙科技园区，黄昏暖光","size":"1024x1024","response_format":"b64_json","output_format":"png"}'

# 多图参考编辑（multipart/form-data，最多 16 张参考图）
curl -sS ${gwURL}/images/edits \\
  -H "X-API-Key: ${keyVal}" \\
  -F "prompt=将 Picture 1 调整为夜景霓虹风格" -F "size=1024x1024" -F "image=@ref1.png"`;
    }

    const fl2vPath = (ui.data && ui.data.defaults && ui.data.defaults.turbo_fl2v_path)
      || "/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors";
    if (lang === "python") {
      return `import json, requests

headers = {"Authorization": "Bearer ${keyVal}"}
print(requests.get("${gwURL}/models", headers=headers, timeout=10).json())

resp = requests.post(
    "${gwURL}/videos/sync",
    headers=headers,
    data={
        "prompt": "海浪拍打礁石的日落海岸，海风与海鸥鸣叫，电影级镜头推进",
        "fps": "24", "num_inference_steps": "21", "flow_shift": "12",
        "aspect_ratio": "16:9", "short_edge": "768",
        "extra_params": json.dumps({"task": "t2va", "duration": 5.0, "audio_flow_shift": 3.0, "sampler_mode": "res_multistep"}),
    },
    timeout=1800,
)
resp.raise_for_status()
open("output.mp4", "wb").write(resp.content)`;
    }
    return `# T2VA 文生音视频（multipart/form-data，直接返回带声 MP4）
curl -sS -X POST ${gwURL}/videos/sync \\
  -H "Authorization: Bearer ${keyVal}" \\
  -F "prompt=海浪拍打礁石的日落海岸，海风与海鸥鸣叫" \\
  -F "fps=24" -F "num_inference_steps=21" -F "flow_shift=12" -F "aspect_ratio=16:9" -F "short_edge=768" \\
  -F 'extra_params={"task":"t2va","duration":5.0,"audio_flow_shift":3.0,"sampler_mode":"res_multistep"}' \\
  -o output.mp4

# FL2VA + Turbo 4 步 LoRA 加速附加参数：
# -F "input_reference=@first_frame.png" -F "num_inference_steps=5" -F "flow_shift=6" -F 'lora={"name":"turbo4","local_path":"${fl2vPath}"}'`;
  }

  function buildProxySnippet(proxy, lang, revealPlain) {
    const origin = buildOrigin(proxy.port || 29104);
    const keyVal = revealPlain ? (proxy.api_key || "") : maskSecret(proxy.api_key);
    if (lang === "python") {
      return `import requests

headers = {"Authorization": "Bearer ${keyVal}"}
print(requests.get("${origin}/api/status", headers=headers, timeout=10).json())

resp = requests.post(
    "${origin}/api/chat/completions",
    headers=headers,
    json={"model": "qwen3.8-27b", "messages": [{"role": "user", "content": "测试统一代理"}], "stream": False},
    timeout=120,
)
print(resp.json())`;
    }
    return `# 查询三模型实时状态
curl -sS ${origin}/api/status -H "Authorization: Bearer ${keyVal}"

# 也可使用 X-Access-Key 请求头
curl -sS ${origin}/api/endpoints -H "X-Access-Key: ${keyVal}"`;
  }

  function renderRoutes(routes) {
    return (routes || []).map(r => {
      const m = String(r.method || "GET").toUpperCase();
      const cls = m === "POST" ? "api-method-post" : (m === "PUT" ? "api-method-put" : "api-method-get");
      return `<div class="api-route-row">
        <span class="api-method ${cls}">${esc(m)}</span>
        <span class="api-route-path">${esc(r.path)}</span>
        <span class="api-route-desc">${esc(r.summary)}</span>
      </div>`;
    }).join("");
  }

  function renderKeyBlock(target, apiKey, label) {
    const shown = !!ui.reveal[target];
    const editing = ui.editingTarget === target;
    const busy = ui.savingTarget === target;
    const displayKey = shown ? (apiKey || "") : maskSecret(apiKey);
    const row = `<div class="api-kv">
      <div class="api-kv-top">
        <span class="api-kv-label">${esc(label)}</span>
        <span class="api-pill-note">${shown ? "明文" : "已脱敏"}</span>
      </div>
      <div class="api-kv-val"><code>${esc(displayKey)}</code></div>
      <div class="api-kv-actions">
        <button type="button" class="btn btn-sm" data-act="toggle-key" data-target="${esc(target)}">${shown ? "🙈 隐藏" : "👁 显示"}</button>
        <button type="button" class="btn btn-sm" data-act="copy" data-kind="key" data-target="${esc(target)}">📋 复制</button>
        <button type="button" class="btn btn-sm" data-act="edit-key" data-target="${esc(target)}" ${busy ? "disabled" : ""}>✏️ 修改</button>
        <button type="button" class="btn btn-sm" data-act="regen-key" data-target="${esc(target)}" ${busy ? "disabled" : ""}>🎲 随机重置</button>
      </div>
    </div>`;
    if (!editing) return row;
    return `${row}<div class="api-edit-box">
      <div class="api-edit-row">
        <input type="text" id="api-key-editor" value="${esc(ui.editDraft)}" placeholder="输入新的 API Key（8~128 位可见 ASCII，不含空格）" autocomplete="off" spellcheck="false" />
        <button type="button" class="btn btn-sm btn-primary" data-act="save-key" data-target="${esc(target)}" ${busy ? "disabled" : ""}>${busy ? "保存中..." : "保存生效"}</button>
        <button type="button" class="btn btn-sm" data-act="cancel-edit" ${busy ? "disabled" : ""}>取消</button>
      </div>
      <div class="api-edit-hint">保存后原子持久化至服务端 0600 密钥文件，毫秒级热生效（无需重启 NPU 模型）。</div>
      ${ui.editError ? `<div class="form-error">${esc(ui.editError)}</div>` : ""}
    </div>`;
  }

  function renderModelCard(model) {
    const info = resolveLiveModel(model);
    const gwURL = `${buildOrigin(model.gateway_port || 29104)}${model.gateway_base_path}`;
    const directURL = `${buildOrigin(model.port)}${model.base_path || "/v1"}`;
    const lang = ui.langByCard[model.id] || "curl";
    const shown = !!ui.reveal[model.id];
    const snippet = buildModelSnippet(model, lang, info, shown);
    const stText = { online: "在线", standby: "按需待命", deploying: "加载中/待就绪", offline: "离线", degraded: "异常" }[info.state] || info.state;
    const lat = info.online && info.latency >= 0 ? ` · ${info.latency}ms` : "";

    return `<article class="card api-card">
      <div class="api-card-head">
        <div class="api-card-head-left">
          <div class="api-card-title">
            <h4>${esc(model.name)}</h4>
            <span class="api-protocol">${esc(model.protocol)}</span>
          </div>
          <div class="api-subtext">${esc(model.category)}</div>
        </div>
        <span class="api-status-tag" title="${esc(info.error || info.activeModelId)}">
          <span class="status-led ${esc(info.state)}"></span>
          <span>${esc(stText)}${esc(lat)}</span>
        </span>
      </div>

      <div class="api-card-body">
        <div class="api-col-main">
          <div class="api-kv-list">
            <div class="api-kv">
              <div class="api-kv-top">
                <span class="api-kv-label">鉴权地址</span>
                <span class="api-pill-note">推荐</span>
              </div>
              <div class="api-kv-val"><code>${esc(gwURL)}</code></div>
              <div class="api-kv-actions"><button type="button" class="btn btn-sm" data-act="copy" data-kind="gw-url" data-target="${esc(model.id)}">📋 复制地址</button></div>
            </div>
            <div class="api-kv">
              <div class="api-kv-top">
                <span class="api-kv-label">Model ID</span>
                <span class="${info.isDetected ? "api-pill-note" : "api-pill-warn"}">${info.isDetected ? "实时探测" : "默认值 · 待就绪"}</span>
              </div>
              <div class="api-kv-val"><code>${esc(info.activeModelId)}</code></div>
              <div class="api-kv-actions"><button type="button" class="btn btn-sm" data-act="copy" data-kind="model-id" data-target="${esc(model.id)}">📋 复制 Model ID</button></div>
            </div>
            ${renderKeyBlock(model.id, model.api_key, "API Key")}
          </div>

          <div class="api-routes">${renderRoutes(model.routes)}</div>
          ${(model.notes && model.notes.length) ? `<ul class="api-notes">${model.notes.map(n => `<li>${esc(n)}</li>`).join("")}</ul>` : ""}

          <div class="api-direct-box">
            <div class="api-direct-line">
              <span>底层直连端口（无鉴权 Key 填 <code>${esc(model.direct_api_key_hint || "EMPTY")}</code>）：<code>${esc(directURL)}</code></span>
              <button type="button" class="btn btn-sm btn-ghost" data-act="copy" data-kind="direct-url" data-target="${esc(model.id)}">复制直连</button>
            </div>
            <div>${esc(model.direct_note || "")}</div>
          </div>
        </div>

        <div class="api-col-code">
          <details class="api-example-box" data-example="${esc(model.id)}" ${ui.openExamples[model.id] ? "open" : ""}>
            <summary>
              <span>调用示例（cURL / Python SDK）</span>
              <span style="font-size:11px;color:var(--text-muted)">${shown ? "已填入明文 Key" : "脱敏预览 · 复制自动写入真实 Key"}</span>
            </summary>
            <div class="api-example-inner">
              <div class="api-example-bar">
                <div class="api-seg">
                  <button type="button" class="api-seg-btn ${lang === "curl" ? "active" : ""}" data-act="lang" data-target="${esc(model.id)}" data-lang="curl">cURL</button>
                  <button type="button" class="api-seg-btn ${lang === "python" ? "active" : ""}" data-act="lang" data-target="${esc(model.id)}" data-lang="python">Python (OpenAI SDK)</button>
                </div>
                <button type="button" class="btn btn-sm btn-primary" data-act="copy" data-kind="snippet" data-target="${esc(model.id)}">📋 一键复制代码</button>
              </div>
              <pre class="api-code"><code>${esc(snippet)}</code></pre>
            </div>
          </details>
        </div>
      </div>
    </article>`;
  }

  function renderProxyCard(proxy) {
    const origin = buildOrigin(proxy.port || 29104);
    const lang = ui.langByCard.webui || "curl";
    const shown = !!ui.reveal.webui;
    const snippet = buildProxySnippet(proxy, lang, shown);

    return `<article class="card api-card api-card-proxy">
      <div class="api-card-head">
        <div class="api-card-head-left">
          <div class="api-card-title">
            <h4>${esc(proxy.name)}</h4>
            <span class="api-protocol">:${esc(proxy.port || 29104)} · Bearer / X-Access-Key</span>
          </div>
          <div class="api-subtext">${esc(proxy.description)}</div>
        </div>
        <span class="api-status-tag"><span class="status-led online"></span><span>0 NPU 隔离在线</span></span>
      </div>

      <div class="api-card-body">
        <div class="api-col-main">
          <div class="api-kv-list">
            <div class="api-kv">
              <div class="api-kv-top"><span class="api-kv-label">服务地址</span></div>
              <div class="api-kv-val"><code>${esc(origin)}</code></div>
              <div class="api-kv-actions"><button type="button" class="btn btn-sm" data-act="copy" data-kind="proxy-url" data-target="webui">📋 复制地址</button></div>
            </div>
            ${renderKeyBlock("webui", proxy.api_key, "访问口令")}
          </div>

          <div class="api-auth-hint">鉴权方式：<code>Authorization: Bearer &lt;API_KEY&gt;</code> 或 <code>X-Access-Key: &lt;API_KEY&gt;</code>。${esc(proxy.auth_note || "")}</div>
          <div class="api-routes">${renderRoutes(proxy.routes)}</div>
        </div>

        <div class="api-col-code">
          <details class="api-example-box" data-example="webui" ${ui.openExamples.webui ? "open" : ""}>
            <summary>
              <span>统一代理调用示例（cURL / Python）</span>
              <span style="font-size:11px;color:var(--text-muted)">${shown ? "已填入明文口令" : "脱敏预览 · 复制自动写入真实口令"}</span>
            </summary>
            <div class="api-example-inner">
              <div class="api-example-bar">
                <div class="api-seg">
                  <button type="button" class="api-seg-btn ${lang === "curl" ? "active" : ""}" data-act="lang" data-target="webui" data-lang="curl">cURL</button>
                  <button type="button" class="api-seg-btn ${lang === "python" ? "active" : ""}" data-act="lang" data-target="webui" data-lang="python">Python</button>
                </div>
                <button type="button" class="btn btn-sm btn-primary" data-act="copy" data-kind="snippet" data-target="webui">📋 一键复制代码</button>
              </div>
              <pre class="api-code"><code>${esc(snippet)}</code></pre>
            </div>
          </details>
        </div>
      </div>
    </article>`;
  }

  function findModel(id) {
    return (ui.data && ui.data.models || []).find(m => m.id === id) || null;
  }

  function handleCopy(kind, target) {
    if (!ui.data) return;
    if (target === "webui") {
      const p = ui.data.proxy;
      if (kind === "proxy-url") return copyText(buildOrigin(p.port || 29104), "WebUI 地址");
      if (kind === "key") return copyText(p.api_key, "WebUI 访问口令");
      if (kind === "snippet") return copyText(buildProxySnippet(p, ui.langByCard.webui || "curl", true), "统一代理示例");
      return;
    }
    const m = findModel(target);
    if (!m) return;
    const info = resolveLiveModel(m);
    if (kind === "gw-url") return copyText(`${buildOrigin(m.gateway_port || 29104)}${m.gateway_base_path}`, `${m.name} 鉴权地址`);
    if (kind === "direct-url") return copyText(`${buildOrigin(m.port)}${m.base_path || "/v1"}`, `${m.name} 直连地址`);
    if (kind === "model-id") return copyText(info.activeModelId, `${m.name} Model ID`);
    if (kind === "key") return copyText(m.api_key, `${m.name} API Key`);
    if (kind === "snippet") return copyText(buildModelSnippet(m, ui.langByCard[m.id] || "curl", info, true), `${m.name} 调用示例`);
  }

  async function mutateKey(target, payload) {
    ui.savingTarget = target;
    ui.editError = "";
    render();
    try {
      const resp = await apiFetch("/api/endpoints/keys", {
        method: "PUT",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ target, ...payload }),
      });
      const res = await resp.json();
      if (!resp.ok) {
        ui.editError = res.error || `HTTP ${resp.status}`;
        toast(ui.editError, "err");
        return;
      }
      if (ui.data) {
        if (target === "webui" && ui.data.proxy) ui.data.proxy.api_key = res.api_key;
        const m = findModel(target);
        if (m) m.api_key = res.api_key;
        if (res.updated_at) ui.data.keys_updated_at = res.updated_at;
      }
      ui.editingTarget = null;
      ui.editDraft = "";
      ui.editError = "";
      toast(res.message || "API Key 已保存并立即热生效", "ok");
    } catch (err) {
      ui.editError = err.message;
      toast("更新密钥失败：" + err.message, "err");
    } finally {
      ui.savingTarget = null;
      render();
    }
  }

  function setActiveTab(tabId, syncURL = true) {
    if (!API_TABS.some(t => t.id === tabId)) return;
    ui.activeTab = tabId;
    if (ui.editingTarget) {
      ui.editingTarget = null;
      ui.editError = "";
    }
    if (syncURL) {
      const url = new URL(window.location.href);
      url.searchParams.set("tab", tabId);
      window.history.replaceState(null, "", url.pathname + url.search + url.hash);
    }
    render();
  }

  function renderTabs() {
    const models = (ui.data && ui.data.models) || [];
    const tabsHTML = API_TABS.map(tab => {
      const matched = models.filter(m => tab.modelIds.includes(m.id));
      const count = matched.length + (tab.includeProxy && ui.data?.proxy ? 1 : 0);
      const states = matched.map(m => resolveLiveModel(m).state);
      let dotState = "deploying";
      if (states.includes("online") || (tab.includeProxy && ui.data?.proxy && !matched.length)) dotState = "online";
      else if (states.includes("standby")) dotState = "standby";
      else if (states.includes("degraded")) dotState = "degraded";
      const active = ui.activeTab === tab.id;
      return `<button type="button" class="api-tab-btn ${active ? "active" : ""}" role="tab" aria-selected="${active ? "true" : "false"}" data-act="tab" data-tab="${esc(tab.id)}">
        <div class="api-tab-head">
          <span class="api-tab-title"><span class="status-led ${esc(dotState)}"></span><span>${esc(tab.title)}</span></span>
          <span class="api-tab-count">${count} 项</span>
        </div>
        <div class="api-tab-sub">${esc(tab.sub)}</div>
      </button>`;
    }).join("");
    return `<div class="api-tabs" role="tablist" aria-label="API 模型分类">${tabsHTML}</div>`;
  }

  function render() {
    const pane = $("#tab-api");
    if (!pane) return;
    if (!ui.data) {
      pane.innerHTML = `<div class="card" style="color:var(--text-muted)">正在加载模型接口清单与实时密钥配置...</div>`;
      return;
    }
    const curHost = window.location.hostname || "127.0.0.1";
    const tabDef = API_TABS.find(t => t.id === ui.activeTab) || API_TABS[0];
    const tabModels = (ui.data.models || []).filter(m => tabDef.modelIds.includes(m.id));
    const modelsHTML = tabModels.map(renderModelCard).join("");
    pane.innerHTML = `<div class="api-page">
      <div class="card api-toolbar">
        <div>
          <h3>API 接口与密钥管理</h3>
          <div class="api-subtext">五大模型均通过 <code>:29104/v1/*</code> 提供标准 OpenAI 鉴权网关；支持在线修改与随机重置 Key，零停机毫秒级热生效。</div>
        </div>
        <div class="row">
          <div class="api-seg" role="group" aria-label="访问地址模式">
            <button type="button" class="api-seg-btn ${ui.hostMode === "current" ? "active" : ""}" data-act="host" data-mode="current">当前访问地址 (${esc(curHost)})</button>
            <button type="button" class="api-seg-btn ${ui.hostMode === "local" ? "active" : ""}" data-act="host" data-mode="local">服务器本机 (127.0.0.1)</button>
          </div>
          <button type="button" class="btn btn-sm" data-act="refresh">刷新接口状态</button>
        </div>
      </div>
      ${renderTabs()}
      <div class="api-grid" role="tabpanel">${modelsHTML}</div>
      ${tabDef.includeProxy && ui.data.proxy ? renderProxyCard(ui.data.proxy) : ""}
    </div>`;

    pane.querySelectorAll("details[data-example]").forEach(el => {
      el.addEventListener("toggle", () => { ui.openExamples[el.dataset.example] = el.open; });
    });
    const editor = $("#api-key-editor", pane);
    if (editor) {
      editor.focus();
      editor.addEventListener("input", () => { ui.editDraft = editor.value; });
      editor.addEventListener("keydown", e => {
        if (e.key === "Enter") { e.preventDefault(); mutateKey(ui.editingTarget, { api_key: editor.value }); }
        if (e.key === "Escape") { ui.editingTarget = null; ui.editError = ""; render(); }
      });
    }
  }

  function bindDelegation() {
    const pane = $("#tab-api");
    if (!pane) return;
    pane.addEventListener("click", e => {
      const btn = e.target.closest("button[data-act]");
      if (!btn) return;
      const act = btn.dataset.act;
      const target = btn.dataset.target;
      if (act === "tab") { setActiveTab(btn.dataset.tab, true); }
      else if (act === "host") { ui.hostMode = btn.dataset.mode; render(); }
      else if (act === "refresh") { loadEndpoints(true); }
      else if (act === "copy") { handleCopy(btn.dataset.kind, target); }
      else if (act === "toggle-key") { ui.reveal[target] = !ui.reveal[target]; render(); }
      else if (act === "lang") { ui.langByCard[target] = btn.dataset.lang; render(); }
      else if (act === "edit-key") {
        const cur = target === "webui" ? (ui.data?.proxy?.api_key || "") : (findModel(target)?.api_key || "");
        ui.editingTarget = target;
        ui.editDraft = cur;
        ui.editError = "";
        render();
      } else if (act === "cancel-edit") {
        ui.editingTarget = null;
        ui.editError = "";
        render();
      } else if (act === "save-key") {
        const editor = $("#api-key-editor", pane);
        mutateKey(target, { api_key: editor ? editor.value : ui.editDraft });
      } else if (act === "regen-key") {
        const name = target === "webui" ? "WebUI 访问口令" : (findModel(target)?.name || target);
        if (!confirm(`确定随机重置 ${name} 的 API Key 吗？重置后旧 Key 将立即失效（HTTP 401）。`)) return;
        mutateKey(target, { regenerate: true });
      }
    });
  }

  async function loadEndpoints(notify = false) {
    if (!state.authenticated) return;
    try {
      const resp = await apiFetch("/api/endpoints");
      if (!resp.ok) throw new Error(`HTTP ${resp.status}`);
      ui.data = await resp.json();
      render();
      if (notify) toast("已刷新 API 接口与密钥状态", "ok");
    } catch (err) {
      if (notify) toast("刷新接口信息失败：" + err.message, "err");
    }
  }

  document.addEventListener("DOMContentLoaded", () => { bindDelegation(); render(); });
  document.addEventListener("srvor:ready", () => loadEndpoints(false));
  document.addEventListener("srvor:tab", e => { if (e.detail === "api") loadEndpoints(false); });
  document.addEventListener("srvor:status", () => { if (ui.data && !ui.editingTarget) render(); });
})();
