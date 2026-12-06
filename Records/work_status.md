# 工作状态存档 (Work Status)

## 📅 2026-12-06 18:14 (CST)
- **✅ Done**:
  - **修正 vLLM-Omni 扩散模型遥测口径误报**：在 [aggregator.go](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/telemetry/aggregator.go) 新增 `normalizeOmniDiffusionMetric`，将 `video`/`z_image`/`qwen_edit`/`image` 在 `Running == 0 && Waiting > 0` 时正在执行的第 1 个单并发异步请求折算为 `Running = 1, Waiting--`；更新 [core.js](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/web/static/core.js) 消除「另有 0 个实时对话/API 请求执行中」生硬文案
  - **补充单测并通过全量校验**：在 [collector_test.go](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/telemetry/collector_test.go) 新增 `TestOmniDiffusionWaitingPromotedToRunning`（覆盖外部 1 条、外部 3 条及 WebUI 自身去重 3 场景），`go vet ./...`、`go test -race -count=1 ./...` 全 19 包与 `node --check core.js` 全绿
  - **无损热更新上线并实时对比实测通过**：确认 `RUNNING=0 QUEUED=0` 后原子切换 `srvor-webui`（未影响 H3 正在执行的 `video_gen_961c7c2fb0ac4814b5c9a267c4414723`）；对比实测 `:29102/metrics` 上报 `waiting=1.0` 时，`/api/telemetry?force=1` 已精确返回 `running=1, queued=0, external_running=1, external_queued=0`
- **⏳ To-Do**:
  - 刷新浏览器查看顶栏实时「1跑 / 执行 1 · 排队 0」状态展示

## 📅 2026-12-06 23:11 (CST)
- **✅ Done**:
  - **修复声纹服务文件格式报错自相矛盾并零中断上线**：更新 [server.py](file:///Users/gemini/Projects/Own/KUNGONG/voiceclone/server.py) `_save_upload` 按实际 `allowed_exts` 区分纯音频与音视频格式提示，在 [test_voiceclone.py](file:///Users/gemini/Projects/Own/KUNGONG/voiceclone/test_voiceclone.py) 新增 `test_upload_format_error_messages`（4/4 通过）；确认空闲后重启 `srvor-voiceclone`（`:29110`）实测 `/v1/voices/learn` 上传 `.mp4` 返回 400「不支持的音频格式: .mp4，请上传 mp3/wav/flac/m4a/ogg/aac/webm」
  - **完成任务剔除排队等待与阶段/总 ETA 理顺本地编译预部署**：在 [progress.go](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/tasks/progress.go)、[manager.go](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/tasks/manager.go)、[music_progress.go](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/tasks/music_progress.go) 与前后端 ETA 时钟模块完成修改并交叉编译上传 `srvor-webui.next`（`16M`，待切换）
  - **保护在途音视频/音乐任务并启动空闲热更守护**：确认 `srvor-webui` 存在 2 个运行中任务（MTV 与图生歌曲）且不中断，拉起远端 `/mnt/data/srvor/webui/apply_pending_update.py` 守护进程待队列清零后自动无损切换上线
- **⏳ To-Do**:
  - 待当前 MTV 与音乐任务全部跑完后，验证 `srvor-webui.next` 自动切换并检查新版耗时与阶段/总 ETA 展示

## 📅 2026-12-07 01:33 (CST)
- **✅ Done**:
  - **全面同步更新全站技术文档**：更新 [README.md](file:///Users/gemini/Projects/Own/KUNGONG/README.md) 第 1–3 节，补齐实时硬件与队列遥测、耗时剔除排队与阶段/总 ETA 校准、19 款统一 LoRA 注册中心与网关透传、Chat 多格式文档解析、音视频与 MTV 双端「AI 对口型」、图生歌曲与 `auto_mtv` 直出、画廊缩略图与免登录 `/watch/redland` 分享、声纹 `separate-vocals` 与格式校验修正等内容
  - **完成源码盘点与运维基线校对**：核对 `webui`（19 个 Go 包与新增前端 JS）、`subtitle`（`lipsync.py` / `467M` ONNX 模型）、LoRA 权重库与远程 `apply_pending_update.py` 无损热更新守护基线，确保文档与代码/线上真实一致
  - **完成 Markdown 格式自动化验收**：校验 [README.md](file:///Users/gemini/Projects/Own/KUNGONG/README.md) 代码块闭合、表格列数对齐及全目录锚点无断链
- **⏳ To-Do**:
  - 审阅并按需提交当前工作区文档与代码变更，或待 `srvor-webui.next` 自动热更切换后查验线上效果
