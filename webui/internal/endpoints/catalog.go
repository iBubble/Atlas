package endpoints

import (
	"srvor-webui/internal/keys"
	"srvor-webui/internal/loras"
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
	musicPort := portFromBaseURL(h.cfg.MusicBaseURL, 29109)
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
				{Method: "GET", Path: "/v1/t2i/loras", Summary: "查询当前已加载且可用的 LoRA 列表与作用说明"},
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
				{Method: "GET", Path: "/v1/i2i/loras", Summary: "查询当前已加载且可用的 LoRA 列表与作用说明"},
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
				{Method: "GET", Path: "/v1/image/loras", Summary: "查询当前已加载且可用的 LoRA 列表与作用说明"},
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
				{Method: "GET", Path: "/v1/video/loras", Summary: "查询当前已加载且可用的 LoRA 列表与作用说明"},
				{Method: "POST", Path: "/v1/video/videos", Summary: "异步提交音视频任务（multipart/form-data，立即返回 video_id，公网大文件推荐）"},
				{Method: "GET", Path: "/v1/video/videos/{video_id}", Summary: "查询异步视频任务进度与状态"},
				{Method: "GET", Path: "/v1/video/videos/{video_id}/content", Summary: "下载已完成的带声 MP4 视频文件"},
				{Method: "POST", Path: "/v1/video/videos/sync", Summary: "同步生成带声 MP4 视频流（multipart/form-data，长超时透传）"},
			},
			Port: videoPort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "POST", Path: "/v1/videos", Summary: "直连异步提交音视频任务"},
				{Method: "GET", Path: "/v1/videos/{video_id}", Summary: "直连查询异步视频任务状态"},
				{Method: "GET", Path: "/v1/videos/{video_id}/content", Summary: "直连下载异步视频成片"},
				{Method: "POST", Path: "/v1/videos/sync", Summary: "直连音视频同步接口"},
			},
			DefaultModel: "MiniMax-H3", DetectedModels: []string{}, State: "deploying",
			Notes: []string{
				"使用 multipart/form-data，支持 t2va（文生）/ fl2va（首尾帧）/ ref2va（主体参考）三类任务",
				"支持通过 lora 字段启用 Turbo LoRA 加速（FL2V 4 步 / Ref2V 8 步）；超长任务亦可改用 /api/videos/tasks 异步队列",
				"输出帧率固定为 24 fps（不可修改），单段输出时长范围为 4–15 秒",
				"请勿调用 /v1/video/chat/completions（MiniMax-H3 不支持对话接口）；公网大文件/长任务建议优先使用异步 POST /v1/video/videos（网关单次请求体上限 512 MB）",
				"默认启用极速优化（5–10 秒约 2–3 分钟）；如需防人物动作变形/液化，可在 extra_params 中传入 \"anti_liquify\": true（耗时将明显增加）",
				"已接入 NPU 6–7 与 YuE2-3B 自动互斥调度：当音乐正在推理时，异步提交会自动排队并在释放后透明转发，避免共卡降速",
			},
		},
		{
			ID: keys.TargetMusic, Name: "YuE2-3B + SheetSage2", Category: "常驻全曲音乐创作与翻唱转谱（NPU 7）",
			Protocol: "YuE2 Music & OpenAI Audio API", GatewayPort: proxyPort, GatewayBasePath: "/v1/music",
			APIKey: snap.Music, AuthMode: "bearer_or_header", AuthHeaders: gwHeaders, AuthNote: gatewayAuthNote,
			Routes: []RouteSpec{
				{Method: "GET", Path: "/v1/music/models", Summary: "查询音乐创作与转谱模型（YuE2-3B / SheetSage2，需 Music Key）"},
				{Method: "GET", Path: "/v1/music/status", Summary: "查询服务就绪态、NPU 7 占用及 MiniMax-H3 共卡忙碌状态"},
				{Method: "GET", Path: "/v1/music/queue", Summary: "查询实时队列长度、当前运行任务与排队任务列表"},
				{Method: "POST", Path: "/v1/music/tasks", Summary: "异步提交音乐创作任务（立即返回 task_id，公网及长任务推荐，免 180s 超时）"},
				{Method: "GET", Path: "/v1/music/tasks", Summary: "查询异步音乐任务列表与排队位次"},
				{Method: "GET", Path: "/v1/music/tasks/{task_id}", Summary: "轮询异步音乐任务阶段、Token 进度与状态"},
				{Method: "GET", Path: "/v1/music/tasks/{task_id}/content", Summary: "下载已完成异步音乐任务的音频流（加 ?format=json 返回 Base64 + ABC）"},
				{Method: "POST", Path: "/v1/music/tasks/{task_id}/cancel", Summary: "中止排队或运行中的音乐任务（幂等返回最新任务状态）"},
				{Method: "DELETE", Path: "/v1/music/tasks/{task_id}", Summary: "中止排队/运行中的音乐任务，或删除已完成的任务与产物"},
				{Method: "POST", Path: "/v1/music/generations", Summary: "同步全曲音乐创作（断连自动中止放锁；支持 JSON 或流式 flac/wav/mp3）"},
				{Method: "POST", Path: "/v1/music/plan", Summary: "仅生成可编辑 ABC 乐谱（CoT 规划，支持 full / melody）"},
				{Method: "POST", Path: "/v1/music/transcribe", Summary: "SheetSage2 上传音频转谱（multipart/form-data，返回 ABC 乐谱、曲速与调性）"},
				{Method: "POST", Path: "/v1/music/audio/speech", Summary: "OpenAI Audio 兼容接口（input 歌词 + instructions 风格，返回音频流）"},
			},
			Port: musicPort, BasePath: "/v1", DirectAuthMode: "none", DirectAPIKeyHint: "EMPTY", DirectNote: directPortNote,
			DirectRoutes: []RouteSpec{
				{Method: "GET", Path: "/v1/models", Summary: "直连模型列表"},
				{Method: "GET", Path: "/v1/status", Summary: "直连状态与共卡占用探测"},
				{Method: "GET", Path: "/v1/queue", Summary: "直连实时队列查询"},
				{Method: "POST", Path: "/v1/tasks", Summary: "直连异步提交音乐创作任务"},
				{Method: "GET", Path: "/v1/tasks/{task_id}", Summary: "直连轮询异步任务状态"},
				{Method: "GET", Path: "/v1/tasks/{task_id}/content", Summary: "直连下载异步任务音频"},
				{Method: "POST", Path: "/v1/tasks/{task_id}/cancel", Summary: "直连中止异步任务"},
				{Method: "DELETE", Path: "/v1/tasks/{task_id}", Summary: "直连取消或删除异步任务"},
				{Method: "POST", Path: "/v1/generations", Summary: "直连全曲音乐创作"},
				{Method: "POST", Path: "/v1/plan", Summary: "直连 ABC 乐谱规划"},
				{Method: "POST", Path: "/v1/transcribe", Summary: "直连 SheetSage2 音频转谱"},
				{Method: "POST", Path: "/v1/audio/speech", Summary: "直连 OpenAI Audio 兼容接口"},
			},
			DefaultModel: "YuE2-3B", DetectedModels: []string{}, State: "deploying",
			Notes: []string{
				"公网及第三方调用强烈推荐使用异步三步流（POST /v1/music/tasks -> GET /v1/music/tasks/{id} -> /content），彻底规避 180s socket hang up",
				"探活请用 GET /v1/music/models 或 /v1/music/status；若用 /generations 做短生成烟测，请显式传 cot=\"off\"、cfg_scale=1.0、max_new_tokens=200",
				"同步接口已内置客户端断连自动中止释放锁机制；且已接入 NPU 6–7 与 MiniMax-H3 视频自动互斥调度，消除共卡降速",
			},
		},
	}

	var lorasByTarget map[string][]loras.LoraSpec
	if h.loras != nil {
		lorasByTarget, _ = h.loras.ListAll()
	}
	for i := range models {
		applyLiveStatus(&models[i], live)
		switch models[i].ID {
		case keys.TargetT2I, keys.TargetI2I, keys.TargetImage, keys.TargetVideo:
			avail := lorasByTarget[models[i].ID]
			if avail == nil {
				avail = []loras.LoraSpec{}
			}
			models[i].AvailableLoras = avail
		}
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
			{Method: "POST", Path: "/api/videos/tasks", Summary: "异步提交音视频任务（原生异步轮询 + 无超时限制防断连）"},
			{Method: "POST", Path: "/api/music/compose-prompt", Summary: "调用 Qwen3.8 根据主题一键生成 YuE2 风格提示词与分段歌词"},
			{Method: "POST", Path: "/api/music/compose-from-image", Summary: "上传或从画廊选图（1~4 张），调用 Qwen3.8 多模态看图生成画面意境、曲风与分段歌词"},
			{Method: "POST", Path: "/api/music/plan", Summary: "调用 YuE2-3B 规划生成可编辑 ABC 乐谱"},
			{Method: "POST", Path: "/api/music/transcribe", Summary: "上传音频调用 SheetSage2 转谱（返回 ABC、曲速与调性）"},
			{Method: "POST", Path: "/api/music/tasks", Summary: "异步提交 YuE2-3B 音乐创作任务并持久化至画廊"},
			{Method: "POST", Path: "/api/music/mtv/storyboard", Summary: "调用 Qwen3.8 为音乐生成多段 MiniMax-H3 MTV 分镜描述"},
			{Method: "POST", Path: "/api/music/mtv/tasks", Summary: "联合 YuE2 歌曲与 MiniMax-H3 文生/图生视频合成完整 MTV MP4"},
			{Method: "GET", Path: "/api/npu5/status", Summary: "查询 NPU 5 当前常驻/4K 模式与切换进度"},
			{Method: "POST", Path: "/api/npu5/switch", Summary: "白名单切换 NPU 5 模式（dual-resident / h3-image-4k）"},
			{Method: "GET", Path: "/api/status", Summary: "探测 6 大模型健康状态与 NPU 5 模式摘要"},
			{Method: "GET", Path: "/api/endpoints", Summary: "获取 6 大模型网关、直连地址与当前 API Key"},
			{Method: "GET", Path: "/api/loras", Summary: "查询各底座当前已加载且可用的 LoRA 列表与作用说明"},
			{Method: "PUT", Path: "/api/endpoints/keys", Summary: "在线热修改或随机重置各模型与 WebUI 密钥"},
		},
	}

	return Response{
		GeneratedAt: nowRFC3339(), KeysUpdatedAt: snap.UpdatedAt,
		Models: models, Proxy: proxy,
		Defaults: status.DefaultsInfo{TurboFL2VPath: h.cfg.TurboFL2VPath, TurboRef2VPath: h.cfg.TurboRef2VPath},
	}
}
