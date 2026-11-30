package endpoints

import (
	"srvor-webui/internal/keys"
	"srvor-webui/internal/status"
)

const (
	gatewayAuthNote = "支持 Authorization: Bearer <API_KEY> 或 X-API-Key: <API_KEY>，修改后毫秒级热生效、零停机"
	directPortNote  = "底层直连端口当前未开启 --api-key（填 EMPTY 即可）；公网及第三方客户端建议优先使用 :29104/v1/* 鉴权地址，改 Key 无需重启 NPU 模型"
)

func (h *Handler) buildResponse(live status.Response) Response {
	llmPort := portFromBaseURL(h.cfg.LLMBaseURL, 29101)
	zImgPort := portFromBaseURL(h.cfg.ZImageBaseURL, 29103)
	qEditPort := portFromBaseURL(h.cfg.QwenEditBaseURL, 29105)
	imagePort := portFromBaseURL(h.cfg.ImageBaseURL, 29106)
	videoPort := portFromBaseURL(h.cfg.VideoBaseURL, 29102)
	proxyPort := portFromListenAddr(h.cfg.ListenAddr, 29104)
	snap := h.keyStore.Snapshot()
	gwHeaders := []string{"Authorization: Bearer <API_KEY>", "X-API-Key: <API_KEY>"}

	models := []ModelEndpoint{
		{
			ID: keys.TargetLLM, Name: "Qwen3.8-27B", Category: "多模态对话与 CAD 审图",
			Protocol: "OpenAI Compatible (vLLM)", GatewayPort: proxyPort, GatewayBasePath: "/v1/llm",
			APIKey: snap.LLM, AuthMode: "bearer_or_header", AuthHeaders: gwHeaders, AuthNote: gatewayAuthNote,
			Routes: []RouteSpec{
				{Method: "GET", Path: "/v1/llm/models", Summary: "查询当前已加载模型列表（需 LLM Key）"},
				{Method: "POST", Path: "/v1/llm/chat/completions", Summary: "文本与多模态对话补全，支持 SSE 零缓冲流式输出"},
			},
			Port: llmPort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "POST", Path: "/v1/chat/completions", Summary: "直连对话接口"},
			},
			DefaultModel: "qwen3.8-27b", DetectedModels: []string{}, State: "deploying",
			Notes: []string{
				"兼容 OpenAI SDK，支持多模态图片理解（image_url）、思考链（reasoning_content）与流式 SSE 透传",
				"修改 Key 后旧 Key 立即返回标准 OpenAI 401，新 Key 立即生效且不中断 NPU 模型服务",
			},
		},
		{
			ID: keys.TargetT2I, Name: "Z-Image-Turbo", Category: "常驻极速文生图（NPU 5 · 原生中文秒出）",
			Protocol: "OpenAI Compatible (vLLM-Omni)", GatewayPort: proxyPort, GatewayBasePath: "/v1/t2i",
			APIKey: snap.T2I, AuthMode: "bearer_or_header", AuthHeaders: gwHeaders, AuthNote: gatewayAuthNote,
			Routes: []RouteSpec{
				{Method: "GET", Path: "/v1/t2i/models", Summary: "查询常驻极速文生图模型（需 T2I Key）"},
				{Method: "POST", Path: "/v1/t2i/images/generations", Summary: "原生中文/英文极速文生图（缺省自动注入 9 步 + guidance_scale=0.0）"},
			},
			Port: zImgPort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "POST", Path: "/v1/images/generations", Summary: "直连文生图（请显式传 num_inference_steps=9, guidance_scale=0.0）"},
			},
			DefaultModel: "Z-Image-Turbo", DetectedModels: []string{}, State: "deploying",
			Notes: []string{
				"常驻 NPU 5 零 Offload，1024×1024 原生中文直出约 3.6–4.4 秒，无需英文扩写",
				"经 /v1/t2i/images/generations 调用若省略步数或引导系数，网关自动补齐 num_inference_steps=9 与 guidance_scale=0.0 防 50 步慢退化",
			},
		},
		{
			ID: keys.TargetI2I, Name: "Qwen-Image-Edit-2511", Category: "常驻图生图与局部编辑（NPU 5 同卡）",
			Protocol: "OpenAI Compatible (vLLM-Omni)", GatewayPort: proxyPort, GatewayBasePath: "/v1/i2i",
			APIKey: snap.I2I, AuthMode: "bearer_or_header", AuthHeaders: gwHeaders, AuthNote: gatewayAuthNote,
			Routes: []RouteSpec{
				{Method: "GET", Path: "/v1/i2i/models", Summary: "查询图生图模型（需 I2I Key）"},
				{Method: "POST", Path: "/v1/i2i/images/edits", Summary: "1~4 张参考图语义编辑（multipart/form-data）"},
			},
			Port: qEditPort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "POST", Path: "/v1/images/edits", Summary: "直连图生图接口"},
			},
			DefaultModel: "Qwen-Image-Edit-2511", DetectedModels: []string{}, State: "standby",
			Notes: []string{
				"与 Z-Image-Turbo 同卡常驻 NPU 5，由 WebUI 共享串行锁防并发 OOM",
				"权重下载完盘后自动启用，支持 1~4 张参考图中文/英文精准改图",
			},
		},
		{
			ID: keys.TargetImage, Name: "MiniMax-H3-Image (按需 4K)", Category: "4K 超清文生图与 16 图参考精绘（NPU 5 按需加载）",
			Protocol: "OpenAI Compatible (vLLM-Omni)", GatewayPort: proxyPort, GatewayBasePath: "/v1/image",
			APIKey: snap.Image, AuthMode: "bearer_or_header", AuthHeaders: gwHeaders, AuthNote: gatewayAuthNote,
			Routes: []RouteSpec{
				{Method: "GET", Path: "/v1/image/models", Summary: "查询按需 4K 图像模型（需 Image Key）"},
				{Method: "POST", Path: "/v1/image/images/generations", Summary: "4K 文生图（支持自动 Qwen3.8 英文扩写）"},
				{Method: "POST", Path: "/v1/image/images/edits", Summary: "多图参考精绘（multipart/form-data，最多 16 张）"},
			},
			Port: imagePort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "POST", Path: "/v1/images/generations", Summary: "直连 4K 文生图"},
				{Method: "POST", Path: "/v1/images/edits", Summary: "直连 16 图编辑"},
			},
			DefaultModel: "MiniMax-H3-Image", DetectedModels: []string{}, State: "standby",
			Notes: []string{
				"默认按需待命（零显存/零内存占用），请在 WebUI「4K 文生图与改图」页或 POST /api/npu5/switch 一键拉起",
				"请省略 negative_prompt 及非 1.0 的 guidance_scale，避免破坏默认 PDD 蒸馏步数效果",
			},
		},
		{
			ID: keys.TargetVideo, Name: "MiniMax-H3", Category: "文生/图生音视频生成（NPU 6–7）",
			Protocol: "vLLM-Omni Video Sync API", GatewayPort: proxyPort, GatewayBasePath: "/v1/video",
			APIKey: snap.Video, AuthMode: "bearer_or_header", AuthHeaders: gwHeaders, AuthNote: gatewayAuthNote,
			Routes: []RouteSpec{
				{Method: "GET", Path: "/v1/video/models", Summary: "查询当前已加载音视频模型（需 Video Key）"},
				{Method: "POST", Path: "/v1/video/videos/sync", Summary: "同步生成带声 MP4 视频流（multipart/form-data，长超时透传）"},
			},
			Port: videoPort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "POST", Path: "/v1/videos/sync", Summary: "直连音视频同步接口"},
			},
			DefaultModel: "MiniMax-H3", DetectedModels: []string{}, State: "deploying",
			Notes: []string{
				"使用 multipart/form-data，支持 t2va（文生）/ fl2va（首尾帧）/ ref2va（主体参考）三类任务",
				"支持通过 lora 字段启用 Turbo LoRA 加速（FL2V 4 步 / Ref2V 8 步）；超长任务亦可改用 /api/videos/tasks 异步队列",
			},
		},
	}

	for i := range models {
		applyLiveStatus(&models[i], live)
	}

	proxy := ProxyEndpoint{
		Target: keys.TargetWebUI, Name: "WebUI 登录与统一代理",
		Description: "用于浏览器登录实验台及调用 /api/* 异步队列、NPU 5 按需切换、画廊、健康探测与密钥管理接口（0 NPU 隔离容器）",
		Port:        proxyPort, BasePath: "/api", AuthMode: "bearer_or_header", APIKey: snap.WebUI,
		Headers:  []string{"Authorization: Bearer <API_KEY>", "X-Access-Key: <API_KEY>"},
		AuthNote: "修改后新登录与 API 请求立即生效；保持 WEBUI_SESSION_SECRET 不变，当前浏览器会话不会掉线",
		Routes: []RouteSpec{
			{Method: "POST", Path: "/api/chat/completions", Summary: "统一鉴权代理多模态对话（支持 SSE 流式）"},
			{Method: "POST", Path: "/api/t2i/tasks", Summary: "提交 Z-Image-Turbo 常驻文生图任务（默认 9 步秒出）"},
			{Method: "POST", Path: "/api/i2i/tasks", Summary: "提交 Qwen-Image-Edit-2511 常驻图生图任务（1~4 图）"},
			{Method: "POST", Path: "/api/images/tasks", Summary: "提交按需 4K MiniMax-H3-Image 文生/多图编辑任务"},
			{Method: "POST", Path: "/api/videos/tasks", Summary: "异步提交音视频任务（1800s 队列防断连）"},
			{Method: "GET", Path: "/api/npu5/status", Summary: "查询 NPU 5 当前常驻/4K 模式与切换进度"},
			{Method: "POST", Path: "/api/npu5/switch", Summary: "白名单切换 NPU 5 模式（dual-resident / h3-image-4k）"},
			{Method: "GET", Path: "/api/status", Summary: "探测 5 大模型健康状态与 NPU 5 模式摘要"},
			{Method: "GET", Path: "/api/endpoints", Summary: "获取 5 大模型网关、直连地址与当前 API Key"},
			{Method: "PUT", Path: "/api/endpoints/keys", Summary: "在线热修改或随机重置各模型与 WebUI 密钥"},
		},
	}

	return Response{
		GeneratedAt: nowRFC3339(), KeysUpdatedAt: snap.UpdatedAt,
		Models: models, Proxy: proxy,
		Defaults: status.DefaultsInfo{TurboFL2VPath: h.cfg.TurboFL2VPath, TurboRef2VPath: h.cfg.TurboRef2VPath},
	}
}
