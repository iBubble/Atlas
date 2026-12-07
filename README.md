# SRVOR 昇腾多模态大模型综合实验台 · 按菜单功能全站技术文档

> **计算底座**：华为昇腾 `Atlas 800I A2`（`8 × Ascend 910B4-1 64 GB`，`NPU 4–7` 独立隔离栈，`NPU 0–3` 现网红线区零触碰）
> **架构模式**：Go 1.24 零 NPU 控制台（`srvor-webui` `:29104`、`srvor-studio` `:29107 -> :29105`）+ 纯 CPU 微服务边车（`srvor-subtitle` `:29196`、`srvor-voiceclone` `:29110`、`srvor-npu5-switchd` `:29195`）+ NPU 4–7 异构大模型栈

---

## 目录

- [1. 全局基础设施与网络拓扑](#1-全局基础设施与网络拓扑)
- [2. 按菜单功能分类的技术文档（WebUI 10 大菜单 + 独立工坊）](#2-按菜单功能分类的技术文档webui-10-大菜单--独立工坊)
  - [菜单 1：多模态对话（`/chat`）](#菜单-1多模态对话chat)
  - [菜单 2：文生图（`/t2i`）](#菜单-2文生图t2i)
  - [菜单 3：图生图（`/i2i`）](#菜单-3图生图i2i)
  - [菜单 4：4K 文生图与改图（`/image`）](#菜单-44k-文生图与改图image)
  - [菜单 5：音视频生成（`/video`）](#菜单-5音视频生成video)
  - [菜单 6：白模换角（`/recast`）](#菜单-6白模换角recast)
  - [菜单 7：音乐创作 & AI MTV 导演工坊（`/music`）](#菜单-7音乐创作--ai-mtv-导演工坊music)
  - [菜单 8：声音克隆工坊（`/voiceclone`）](#菜单-8声音克隆工坊voiceclone)
  - [菜单 9：作品画廊（`/gallery`）与免登录展映分享](#菜单-9作品画廊gallery与免登录展映分享)
  - [菜单 10：API 接口与热改密钥（`/api-docs`）](#菜单-10api-接口与热改密钥api-docs)
  - [独立工坊：学生设计作业 AI 全链路视频工坊（`srvor-studio`）](#独立工坊学生设计作业-ai-全链路视频工坊srvor-studio)
- [3. 模型权重盘点、源码结构与运维手册](#3-模型权重盘点源码结构与运维手册)

---

## 1. 全局基础设施与网络拓扑

### 1.1 系统总体拓扑

```mermaid
flowchart TB
  Client["浏览器 / OpenAI SDK 客户端"] -->|"HTTP :29104 / :29105"| FRPS["公网 FRP (47.103.55.200:7000)"]
  FRPS --> FRPC["宿主机 frpc 0.72.0 (systemd)"]

  subgraph Host["Atlas 800I A2 (openEuler 22.03 aarch64 · 192核 Kunpeng 920 · 1.0 TiB RAM)"]
    WebUI["srvor-webui (:29104, Go 1.24, 0 NPU)"]
    Studio["srvor-studio (:29107 -> FRP :29105, Go 1.24, 纯 CPU)"]
    Subtitle["srvor-subtitle (:29196, FastAPI + Whisper + ONNX 白模/对口型 + FFmpeg 4.2.4)"]
    VoiceClone["srvor-voiceclone (:29110, Demucs + CAMPPlus + RMVPE + Seed-VC CPU)"]
    Switchd["srvor-npu5-switchd (:29195, 按需模式切换)"]

    NPU4["NPU 4: srvor-llm (Qwen3.8-27B-w8a8, :29101)"]
    NPU5Res["NPU 5 常驻: Z-Image-Turbo (:29103) + Qwen-Image-Edit (:29105)"]
    NPU5OD["NPU 5 按需: MiniMax-H3-Image 4K (:29106)"]
    NPU67["NPU 6-7: MiniMax-H3 视频 (:29102) + NPU 7 协驻 YuE2-3B & SheetSage2 (:29109)"]
    NPU03["NPU 0-3 现网生产红线区（零挂载、严禁触碰）"]
  end

  FRPC --> WebUI
  FRPC --> Studio
  WebUI --> NPU4
  WebUI --> NPU5Res
  WebUI --> NPU5OD
  WebUI --> NPU67
  WebUI --> Subtitle
  WebUI --> VoiceClone
  WebUI --> Switchd
  Subtitle --> NPU4
  Studio --> NPU4
  Studio --> NPU5Res
  Studio --> NPU67
```

### 1.2 硬件节点与 NPU 分配基线

| 维度 | 参数详情 |
| :--- | :--- |
| **主机与 CPU** | `localhost.localdomain` / `aarch64` · 华为 Kunpeng 920 5250（4 Socket，192 逻辑核，8 NUMA 节点） |
| **系统与内存** | `openEuler 22.03 LTS`（内核 `5.10.0-60.139.0.166`）· `1.0 TiB` RAM（全栈稳态余量约 `190–200 GiB`） |
| **NPU 驱动** | `8 × Ascend 910B4-1`（`64 GB HBM / 卡`），`Driver 25.2.0`（`ascendhal 7.35.23`） |
| **通信网卡** | `enp189s0f3`: `10.69.76.4/24`（`HCCL_IF_IP`）；`enp189s0f1`: `192.168.100.4/24` |
| **存储与红线** | **SRVOR 独占 `/mnt/data/srvor/`（3.5T NVMe）**；`/home`（96% 满）**严禁写入**；`NPU 0–3` **严禁挂载** |

| 卡号 | PCIe Bus ID | 绑定服务与端口 | CPU 绑核 | 稳态显存占用 |
| :--- | :--- | :--- | :--- | :--- |
| `NPU 0–3` | `0000:C1/C2/81/82:00.0` | **现网生产业务**（`qwen3-32b` / `deepseek-r1-70b` / OCR） | — | **严禁触碰** |
| `NPU 4` | `0000:01:00.0` | `srvor-llm`（`Qwen3.8-27B-w8a8` `:29101`） | `0-11` | `~57–58 / 64 GB` |
| `NPU 5` | `0000:02:00.0` | 常驻 `srvor-z-image`（`:29103`）+ `Qwen-Image-Edit`（`:29105`），按需切换 `srvor-h3-image`（`:29106`） | `12-23` | `~50–58 / 64 GB` |
| `NPU 6–7` | `0000:41:00.0` · `0000:42:00.0` | `srvor-h3-video`（`MiniMax-H3` `:29102`）+ `NPU 7` 协驻 `srvor-yue2`（`YuE2-3B + SheetSage2` `:29109`） | `48-71` | `NPU6 ~18G`，`NPU7 ~29G` |

### 1.3 公网 FRP 与本机端口映射总表

| 服务名称 | 本机监听 | 公网入口（`47.103.55.200`） | 运行载体 / 说明 |
| :--- | :--- | :--- | :--- |
| `srvor-webui` | `0.0.0.0:29104` | `:29104`（启用压缩） | **全站 WebUI 与 `/v1/*` 鉴权总入口** |
| `srvor-studio` | `127.0.0.1:29107` | `:29105`（启用压缩） | 学生设计作业 AI 全链路视频工坊 |
| `srvor-llm` | `0.0.0.0:29101` | `:29101` | `Qwen3.8-27B` 直连端口 |
| `srvor-h3-video` | `0.0.0.0:29102` | `:29102` | `MiniMax-H3` 直连端口 |
| `srvor-z-image` | `0.0.0.0:29103` | `:29103` | `Z-Image-Turbo` 直连端口 |
| `srvor-qwen-edit` | `0.0.0.0:29105` | 经 `:29104/v1/i2i` | `Qwen-Image-Edit-2511`（与 `z-image` 同容器） |
| `srvor-h3-image` | `0.0.0.0:29106` | 经 `:29104/v1/image` | `MiniMax-H3-Image` 4K（默认 `standby`） |
| `srvor-yue2` | `127.0.0.1:29109` | 经 `:29104/v1/music` | `YuE2-3B + SheetSage2` |
| `srvor-voiceclone` | `127.0.0.1:29110` | 经 `:29104/api/{voiceclone,music/voices}` | 纯 CPU 声纹学习与克隆服务 |
| `srvor-npu5-switchd` | `127.0.0.1:29195` | 仅回环 | NPU 5 模式热切守护进程 |
| `srvor-subtitle` | `127.0.0.1:29196` | 仅回环 | 纯 CPU Whisper / ONNX 白模 / FFmpeg MTV 边车 |

- **FRP 长连接与抗断配置**：`frps v0.67.0`（`vhostHTTPTimeout=3600`、`tcpKeepalive=7200`）；`frpc v0.72.0`（`tcpMux=true`、`poolCount=5`、`heartbeatInterval=20`）。
- **容器安全、并发锁与「永不超时」任务调度基线**：新增容器统一 `Privileged=false`、`CapAdd=None`、`SecurityOpt=[label=disable]`、`FROM scratch`；WebUI 使用分组串行信号量：`npu5`（并发 `1`，串联 `z_image`/`qwen_edit`/`image`）、`npu67`（并发 `1`，串联 `video`/`recast`/`mtv`/`music`，并与开放网关 `/v1/video`、`/v1/music` 联动实现跨链路 NPU 6–7 视频/音乐互斥）、`voiceclone`（并发 `1`）。异步任务超时配置 `WEBUI_{IMAGE,VIDEO,MUSIC,SUBTITLE}_TIMEOUT_S` 默认均为 **`0`（不设强制超时上限，HTTP 客户端仅限制 TCP 建连 `10s`，仅响应用户主动取消）**；若显式配置正数超时，也仅在获取对应硬件并发信号量后才开始计时（避免高并发排队期间误超时）。
- **单排顶栏与实时硬件/队列遥测（`GET /api/telemetry`）**：`webui/internal/telemetry/` 实时聚合宿主机 `NPU 4–7`（功率/温度/AICore/显存）、`NPU 0–3` 现网参考功耗与核心负载、CPU/内存状态及 6 大模型并发队列快照；内置 `normalizeOmniDiffusionMetric` 修正 `vLLM-Omni` 扩散模型在单并发异步推理期间 `/metrics` 上报 `running=0, waiting>0` 的口径误报；前端顶栏（`core.js`/`styles.css`）采用桌面端单排紧凑胶囊与悬停实时详情卡。
- **任务耗时剔除排队与阶段/总 ETA 校准**：任务引擎（`tasks/progress.go`、`manager.go`、`music_progress.go`）严格从获取到计算资源（`StartedAt`）起算耗时（排队中及排队中取消耗时恒为 `0`），并将音乐生成的顶部全曲总剩余 `ETASeconds` 与下方 `ProgressDetail`「本阶段约剩」（强制约束 `stageRem <= totalRem`）拆分展示；前端排队卡片固定显示「排队等待中」且不跳秒，运行态按 `(status, stage, serverEta)` 动态刷新倒计时上限消除跨阶段倒挂。
- **统一 LoRA 注册中心（`GET /api/loras`）**：`webui/internal/loras/registry.go` 动态扫描校验 `/mnt/data/srvor/weights/loras/catalog.json` 与官方 Turbo 权重，统一纳管 `t2i`（6 款）、`i2i`（5 款）、`image`（4 款）、`video`（4 款）共 19 款已验证 PEFT LoRA，经前端 `mountLoraPicker` 及 `/v1/*` 网关按模型按任务透传生效。

---

## 2. 按菜单功能分类的技术文档（WebUI 10 大菜单 + 独立工坊）

### 菜单 1：多模态对话（`/chat`）
- **定位与入口**：WebUI 首页菜单 `/chat`（对应前端 `chat.js`、后端 `webui/internal/proxy/chat.go`、`chat_media.go`）。
- **核心模型**：`srvor-llm`（`Qwen3.8-27B-w8a8`，常驻 `NPU 4`，`:29101`）。
  - 启动参数：`--quantization ascend --gpu-memory-utilization 0.88 --max-model-len 32768 --max-num-batched-tokens 8192 --max-num-seqs 24`，启用 `--reasoning-parser qwen3` 思考链解析、`--enable-auto-tool-choice --tool-call-parser qwen3_coder`、MTP 2 词元投机解码、`FULL_DECODE_ONLY` 图捕获（sizes `[3,6,12,24,48,72]`）与 `--mm-encoder-tp-mode data` 27 层 ViT 图像编码。
- **前端与文档/音视频理解技术**：
  - 集成离线 `pdfjs-dist@4.10.38`，支持 PDF 双通道解析（文字抽取 + 页面图像渲染 + 页码筛选 + CAD 审图识别）。
  - 支持前端多格式文档/压缩包解析（`chat-attachments.js`、`office-word.js`、`office-sheet.js`、`office-ppt.js`、`text-zip-reader.js`、`doc-utils.js`）：支持 `.docx`（图文混合/纯文本）、Excel 工作表（多表勾选与行范围裁剪转 Markdown）、PPT、纯文本及 ZIP 压缩包本地结构化提取。
  - 支持直接上传视频/音频文件（`media-reader.js`）：经 `POST /api/chat/parse-media` 转发至 `srvor-subtitle` `/v1/media/understand`（纯 CPU 抽帧 + `faster-whisper small` 音轨转写 + `ffmpeg` 媒体分析），形成图文音结构化上下文交由 `Qwen3.8` 深度推理。
  - 思考链实时可视化与 SSE 零缓冲流式响应。
- **核心接口**：`POST /api/chat/completions`、`POST /api/chat/parse-media`；网关鉴权路由：`POST /v1/llm/chat/completions`、`GET /v1/llm/models`。

### 菜单 2：文生图（`/t2i`）
- **定位与入口**：极速原生中文文生图页面 `/t2i`（`t2i.js`、`webui/internal/proxy/t2i.go`）。
- **核心模型**：`Z-Image-Turbo`（`srvor-z-image`，常驻 `NPU 5`，`:29103`，`32.90 GB` 权重）。
  - 单卡 `BF16` 零 Offload 常驻运行；网关自动注入 `--default-sampling-params '{"0":{"num_inference_steps":9,"guidance_scale":0.0}}'`，防止外部客户端省略步数引发 50 步慢退化。
  - 集成 `Qwen3.8` 提示词自动扩写与 6 款已验证 PEFT LoRA 选配（`Detail Slider`、`Light Slider`、`PhotoBOX 镜头视角控制`、`Cinematic Film Still`、`Realism`、`Classic Painting`）。
  - 原生直出 `1024×1024` 中英文提示词秒级出图（公网实测 `~1.2–4.4s`），与 `Qwen-Image-Edit` / `MiniMax-H3-Image` 共享 WebUI `npu5` 串行信号量防止并发 OOM。
- **核心接口**：`POST /api/t2i/tasks`（异步任务入队、画廊自动归档）；网关：`POST /v1/t2i/images/generations`、`GET /v1/t2i/models`。

### 菜单 3：图生图（`/i2i`）
- **定位与入口**：图像语义编辑页面 `/i2i`（`i2i.js`、`webui/internal/proxy/i2i.go`）。
- **核心模型**：`Qwen-Image-Edit-2511`（`srvor-qwen-edit`，与 `Z-Image-Turbo` 同容器协驻 `NPU 5` `:29105`，`57.72 GB` 权重）。
  - 因非特权容器模式下 Ascend Driver 禁止多容器共享同一 `/dev/davinci5`，通过同容器双进程 + `--enable-layerwise-offload` 实现单卡双常驻。
  - 支持 1~4 张参考图语义编辑、风格重构、局部增删与画质修缮，支持原生中文/英文指令、5 款已验证 PEFT LoRA 选配（`Multiple Angles`、`Upscale 2K`、`Blender Light Transfer`、`Material Preview`、`Extract Texture`）与 `npu5` 串行排队锁。
- **核心接口**：`POST /api/i2i/tasks`；网关：`POST /v1/i2i/images/edits`、`GET /v1/i2i/models`。

### 菜单 4：4K 文生图与改图（`/image`）
- **定位与入口**：4K 超清图像创作 `/image`（`image.js`、`webui/internal/proxy/image.go`、`webui/internal/npu5/switchd.go`）。
- **核心模型**：`MiniMax-H3-Image`（`:29106`，`68.65 GB` 权重，软链接去重复用 `MiniMax-H3/FL2VA/text_encoder`）。
- **按需热切守护进程（`srvor-npu5-switchd`）**：
  - 监听 `127.0.0.1:29195`，纯 Python 标准库实现、`shell=False`、基于 `/mnt/data/srvor/webui/data/switch_token`（`0600`）白名单鉴权。
  - 默认 `dual-resident`（零占用待命 `standby`）；用户进入 `/image` 点击拉起或调 `POST /api/npu5/switch` 后，自动切换 `h3-image-4k` 模式并加载 `/mnt/data/srvor/patches/vllm-omni-h3-image/` 补丁（`--enable-distributed-layerwise-offload --dlo-no-use-allgather`）。
  - 集成 `Qwen3.8-27B` 自动英文扩写（`POST /api/prompt/expand`）、4 款已验证 PEFT LoRA 选配（`Super-Detail 4MP`、`Reference Fidelity`、`Outpaint`、`Realmforge Fantasy Anime`）与最多 16 张参考图上传规范化（`image_normalize.go`，含 MPO/EXIF 方向修正）。
- **核心接口**：`GET /api/npu5/status`、`POST /api/npu5/switch`、`POST /api/images/tasks`、`POST /api/prompt/expand`；网关：`POST /v1/image/images/{generations,edits}`。

### 菜单 5：音视频生成（`/video`）
- **定位与入口**：音视频同步生成工作台 `/video`（`video.js`、`webui/internal/proxy/video.go`）。
- **核心模型**：`MiniMax-H3`（`srvor-h3-video`，`NPU 6–7` `2P` 并行，`:29102`，`210.33 GB` 权重）。
  - **2P 分布式并行与补丁优化**：启用 `--num-gpus 2 --usp 2 --ring 1 --text-encoder-tp-size 2`、`--quantization int8`、DLO 分布式逐层卸载、VAE Tile 并行（`--vae-parallel-mode tile --vae-use-tiling --vae-patch-parallel-size 2`）。
  - 启动自动幂等应用 `/mnt/data/srvor/patches/Minimax-H3-Optimization/` 三补丁（修复双 DiT `transformers_ref` 刷新 Bug、`res_multistep` 采样与无重启热切 `anti_liquify` 档位：`false`/`true`/`"max"`，平衡版采用 `RAINFUSION_ATTN sparsity=0.55` + `Cache-DiT Fn=2, Bn=1, R=0.10`）。
  - **三种任务模式、Turbo LoRA 与风格 LoRA**：`t2va`（文生音视频）、`fl2va`（1~2 张首尾帧，支持 `FL2V 4-step Turbo LoRA`）、`ref2va`（参考图/视频主体一致生成，支持 `Ref2V 8-step Turbo LoRA`），`fps=24`、`short_edge=768`；支持选配 4 款已验证 `MiniMax-H3` PEFT LoRA（`Realism Slider`、`Locked Stabilization`、`Bullet Time`、`Video Age Slider`）。
  - **单镜视频断点续接**：通过 `resume_video_jobs.json` 与 `videoProxy.ResumeFromFile` 支持 WebUI 重启后无损接管正在推理中的单镜上游视频任务。
- **纯 CPU AI 对口型与硬字幕边车（`srvor-voiceclone` + `srvor-subtitle`）**：
  - 勾选 **「👄 开启 AI 对口型」** 后，WebUI 自动先经 `srvor-voiceclone` `POST /v1/voices/separate-vocals` 剥离 16kHz 单声道纯人声，再调用 `srvor-subtitle` `POST /v1/videos/lip-sync`（`subtitle/lipsync.py`：`SCRFD-2.5G` + `Wav2Lip-GAN-96` + `GFPGAN-1.4` CPU ONNX 流水线，内置**正脸置信度门控、关键点旋转校平与精准口周渐变蒙版**）逐帧对齐歌手/人物唇形，随后可串联硬字幕烧录。
  - 勾选硬字幕后调用 `POST /v1/subtitles/burn`：`ffmpeg` 提取 16kHz 单声道 WAV -> `faster-whisper small`（INT8 CPU, `SUBTITLE_CPU_THREADS=12`）带 VAD 转写 -> `Qwen3.8` 校对与中英互译（支持 `zh`/`en`/`zh,en`）-> 生成 ASS 自适应字体字幕 -> FFmpeg `4.2.4`（`libx264 -preset fast -crf 18`, 音频 `-c:a copy`）烧录，静音自动跳过保留原片。
- **核心接口**：`POST /api/videos/tasks`；网关：`POST /v1/video/videos/sync`。

### 菜单 6：白模换角（`/recast`）
- **定位与入口**：自动化视频 3D 白模与角色替换 `/recast`（`recast.js`、`webui/internal/proxy/recast.go`、`subtitle/whitemodel.py`、`whitemodel_shader.py`）。
- **端到端五段流水线**：
  1. **纯 CPU 3D 哑光泥塑白模生成（`POST /v1/whitemodel/generate`）**：并发执行 `Depth-Anything-V2-Small`（量化 ONNX）深度推理 + `RMBG-1.4`（量化 ONNX）主体分割，支持 `subject_clay`（主体泥塑白模保留原始场景光影与背景）、`full_clay`（全画面 3D 白模）与 `passthrough` 直换模式，输出 24fps H.264 驱动视频与白模首帧 PNG。
  2. **Qwen3.8-27B 多模态换角提示词合成**：联合分析原视频关键帧、白模结构图与目标角色图生成精准动作/光照描述。
  3. **Qwen-Image-Edit-2511 首帧定妆（NPU 5 `npu5` 锁）**：将新角色形象严丝合缝贴合至白模首帧姿体。
  4. **MiniMax-H3 `Ref2VA` + `Ref2V 8-step Turbo`（NPU 6–7 `npu67` 锁）**：以白模作为运动结构约束参考视频生成目标角色连续表演。
  5. **三联对比展示**：WebUI 任务卡同框呈现「原始视频 / 3D 白模 / 换角成片」，支持同步硬字幕烧录。
- **核心接口**：`POST /api/recast/tasks`、`POST /v1/whitemodel/generate`。

### 菜单 7：音乐创作 & AI MTV 导演工坊（`/music`）
- **定位与入口**：全栈音乐与 MTV 一站式创作台 `/music`（`music.js`、`webui/internal/proxy/music*.go`、`mtv*.go`、`webui/internal/promptexpand/music_compose.go`、`music_from_image.go`、`mtv_storyboard.go`）。
- **核心引擎**：`srvor-yue2`（`YuE2-3B` + `YuE2-Vae` + `SheetSage2` + `MERT-v2-FullSong`），作为 `srvor-h3-video` 同容器隔离 venv 协驻进程常驻 `NPU 7`（`127.0.0.1:29109`），输出 `48 kHz` 立体声 `FLAC / WAV / MP3`。
  - **断连秒级中止、异步任务队列与 NPU 6–7 跨链路互斥**：`music/server.py` 为同步接口接入 `_run_request_cancellable` 断连监听，客户端超时挂断后立即触发 `yue2` 原生 `cancelled` 回调安全中止并释放引擎锁，消除僵尸任务排队雪崩；新增 `music/task_manager.py`（FIFO 异步队列与磁盘持久化）暴露 `POST/GET/DELETE /v1/music/tasks*` 与 `/v1/music/{status,queue}`；`engine.py` 探测 `MiniMax-H3` `/metrics` 自动进入 `waiting_npu` 避让，同时 WebUI `npu67` 并发组与视频网关（`video_npu7_mutex.go`）延迟队列双向避让音乐推理，避免共卡 `5–8×` 降速。
- **五大工作流与全流程（1~5）自定义声纹支持**：
  1. **原创文生歌曲（`1. 原创文生歌曲`）**：集成 `Qwen3.8-27B` AI 灵感作曲助手（`POST /api/music/compose-prompt`），一键生成英文曲风标签 + 分段歌词（`[intro]`/`[verse]`/`[chorus]`/`[bridge]`/`[outro]`）；通过 `music_progress.go` 实时解析 `yue2.log` 速率实现秒级平滑 ETA 倒计时；支持勾选 **「生成完自动触发 MV（`auto_mtv`）」**，全曲出炉后自动联动生成对应 MV（含模式/比例/转场/字幕风格与可选 AI 对口型）。
  2. **图生歌曲（`2. 🖼️ 图生歌曲`）**：支持本地上传或从作品画廊选取 1~4 张参考图，由 `Qwen3.8-27B`（`POST /api/music/compose-from-image`、`promptexpand/music_from_image.go`）多模态赏析画面意境与情绪脉络，自动谱写匹配曲风标签与分段歌词，支持预览微调或一键直出歌曲，同样支持勾选 `auto_mtv` 自动直出 MV。
  3. **白盒 ABC 乐谱（`3. 白盒 ABC 乐谱`）**：支持 `POST /api/music/plan` 先规划可编辑 ABC 曲谱，再基于手工/AI 调整的乐谱二次渲染成品。
  4. **参考音频翻唱（`4. 参考音频翻唱`）**：支持拖放上传 `.mp3/.wav/.flac/.m4a`，通过 `SheetSage2`（`POST /api/music/transcribe`）扒出旋律/和弦 ABC 乐谱并改写词曲翻唱。
  5. **AI MTV 导演工坊（`5. 🎬 生成 MTV`）**：
     - 支持选定画廊歌曲或上传本地音频，通过 `POST /api/music/mtv/extract-lyrics` 与 Whisper 提取歌词并由 `Qwen3.8` 自动按全曲时长合句规划至多 `24` 段电影级分镜（支持 `T2VA` / `FL2VA + Z-Image 自动关键帧` / `Ref2VA` + Turbo LoRA），内置 `mtv_exec.go` 实时 `tqdm` 进度探测与 `.mtv_cache/` 单镜缓存；
     - **歌唱专用 Whisper 精确对齐 & AI 对口型**：`subtitle/asr.py` `transcribe_singing` 关闭 VAD 误杀伴奏人声、保留词级时间戳；`mtv_composer.py` 在起唱前 `~1.0s` 预显歌词并随唱毕同步消失，自动跳过前奏与间奏；勾选 **「👄 AI 对口型」** 后结合 `Qwen3.8` 主唱正面近景导演提示词、Demucs 纯人声提取与 `subtitle/lipsync.py` CPU ONNX 逐帧对齐歌手唇形；
     - **10 款艺术字字幕预设与实时视觉下拉选框**：内置 `classic`（现代净白）、`brush_ink`（水墨狂草 `Ma Shan Zheng`）、`cursive_wind`（龙藏行草 `Long Cang`）、`xiaowei_art`（站酷小薇 `ZCOOL XiaoWei`）、`neon_cyber`（赛博霓虹）、`gold_luxury`（香槟鎏金）、`cinnabar_seal`（朱砂丹印）、`aurora_dream`（极光梦幻）、`retro_amber`（复古胶片）、`minimal_float`（极简清透），宿主机 `/usr/share/fonts/custom-art/` 只读挂载至 WebUI `/art-fonts/` 与 `srvor-subtitle` 共同渲染所见即所得效果；
     - **FFmpeg 4.2.4 真叠化合成**：支持 `crossfade`（叠化）、`fade_black`、`fade_white`、`none`，24fps 精确整帧对齐与 `48 kHz` 立体声混音。
  - **全流程（1~5）通用自定义声纹**：音乐页底部共用「自定义演唱声音」组件，在 **1/2/3/4/5 全流程工作台**均支持三选一：**默认 AI 原声**、**选择系统已有声纹**（`/api/music/voices`）、或**直接上传声音片段文件**（后端在创作/翻唱/MTV 执行时自动调用 `resolveOrLearnVoice` 学习 192 维声纹并经 `Seed-VC` 零样本替换人声且保持原伴奏无损重混，同时通过 `/v1/progress` 轮询同步实时剩余时间展示）。
- **核心接口**：`POST /api/music/{compose-prompt,compose-from-image,plan,transcribe,tasks}`、`GET/POST/DELETE /api/music/voices/*`、`POST /api/music/mtv/{storyboard,extract-lyrics,tasks}`；网关：`GET /v1/music/{models,status,queue}`、`POST/GET/DELETE /v1/music/tasks*`、`POST /v1/music/{generations,plan,transcribe,audio/speech}`。

### 菜单 8：声音克隆工坊（`/voiceclone`）
- **定位与入口**：独立菜单 `/voiceclone`（`voiceclone.js`、`webui/internal/proxy/voiceclone_exec.go`、`webui/internal/voiceclone/client.go`）。
- **底层微服务（`srvor-voiceclone` `127.0.0.1:29110`）**：
  - 纯 CPU（32 线程，不占用 NPU 显存）运行于 `/mnt/data/srvor/venvs/voiceclone/`，整合 `HTDemucs`（81M 人声/伴奏分离）+ `FunASR CAMPPlus`（192 维声纹特征向量）+ `RMVPE`（基频 F0 提取与音域分类/自动半音移调）+ `OpenAI Whisper-Small` 语义编码 + `Seed-VC (44kHz F0 DiT)` + `BigVGAN v2 44kHz 128-band` 声码器；
  - **关键性能工程优化**：在 `engine.py` `_vocode_mel_chunked` 中采用 `128` 帧重叠淡化分块声码合成、`batch=8` 批处理（再提速约 `2.2×`），并局部关闭 `aarch64` 上会导致 1D 卷积 `9×` 降速的 `torch.backends.mkldnn`（32 帧耗时由 `42.25s` 降至 `4.69s`，内存峰值由 `50 GB` 降至 `~3.5 GB`）；
  - **实时进度与冷启动预热**：服务端新增 `GET /v1/progress` 接口，覆盖首次启动 `_load_locked()` 模型冷加载预热（约 `60–75s`），并按文本字数/音频时长生成初始预估；在 Seed-VC DiT 扩散与 BigVGAN 批次重建期间（真机权重校准 `0.50 / 0.50`）依实测速率动态重算 `eta_seconds` 与分块细节；WebUI 后端通过 `startVoiceCloneProgressPoller` 每 `2s` 同步状态，前端任务卡片实时展示 **「预计剩余」** 1 秒平滑倒计时与分块详情；
  - **断连与取消秒级释放锁 & 临时目录保护**：服务端新增 `POST /v1/cancel`、FastAPI 客户端断连监听协程 `_run_cancellable` 与引擎 `_check_cancel()` 检查点（Demucs / DiT / BigVGAN 批次级），取消任务后数秒内安全中止推理并释放 `self._lock`；`convert_song` 全流程（特征提取、DiT 扩散、BigVGAN 重建写盘与混音导出）严格处于 `with self._lock, tempfile.TemporaryDirectory(...)` 作用域内并由 `test_convert_song_keeps_tempdir_and_lock_until_write` 做防回归验证。
  - **纯人声分离接口与严格上传格式校验**：新增 `POST /v1/voices/separate-vocals`（`HTDemucs` 纯人声伴奏剥离，支持音频与 `.mp4/.mov/.mkv/.avi/.m4v` 视频输入，输出 `16kHz` 单声道 WAV 供 AI 对口型使用）；`server.py` `_save_upload` 按接口实际白名单精确区分纯音频（`mp3/wav/flac/m4a/ogg/aac/webm`）与音视频（含 `mp4/mov/mkv/avi/m4v`）格式报错说明。
- **工坊双模式工作流**：
  1. **输入源可选（大标签切换，默认首屏直达文字朗读）**：
     - **🗣️ 输入文字自然朗读（生成音频）**：默认展开自然语言文字输入框（支持中英混读标点停顿、实时字数与预计时长统计 `#vc-text-stats`、一键清空与 4 组口播示例），调用 `edge-tts`（`auto` 按目标声纹中位 F0 `175 Hz` 阈值自动匹配男/女中英文 Neural 韵律，或手动指定 `Yunxi`/`Yunjian`/`Xiaoxiao`/`Xiaoyi`/`Andrew`/`Aria` 及语速 `-25%`~`+25%`）再经 `Seed-VC` 克隆为目标声纹输出 `48 kHz` 高保真 `FLAC / WAV / MP3` 音频（纯 CPU 热态下约 `60s` / 200 字文本 `12` 步扩散约耗时 `16 分钟`，长段落口播推荐将扩散步数设为 `8–10` 步以显著提速）。
     - **🎵 原始声音 / 歌曲换声**：上传本地 `.mp3/.wav/.flac/.m4a/.ogg` 或从系统歌曲库选择，可选「保留背景伴奏/BGM」（音乐换声保留伴奏；干声说话取消勾选跳过 `Demucs` 提速）。
  2. **目标声纹可选**：支持选择系统声纹库（`GET /api/music/voices`，支持试听样本与删除）或即时上传参考声音片段（支持上传后本地 `<audio>` 即时试听，并自动学习可选保存入库）。
- **核心接口**：`POST /api/voiceclone/tasks`、`GET /v1/progress`、`POST /v1/cancel`、`POST /v1/voices/{learn,convert,tts-clone,separate-vocals}`、`GET/DELETE /v1/voices/*`。

### 菜单 9：作品画廊（`/gallery`）与免登录展映分享
- **定位与入口**：统一持久化媒体资产归档 `/gallery`（`gallery.js`、`webui/internal/gallery/`）及免登录公开展映页 `/watch/redland` 与 `/watch/looking-at-you`（`webui/internal/share/`）。
- **核心能力**：
  - 统一持久化管理 `images/`、`videos/`、`music/`（包含 `YuE2` 歌曲、`Seed-VC` 克隆音频与带 MTV 歌词的视频）及旁路 `<filename>.json` 元数据（风格、歌词、ABC 乐谱、音色名、耗时、参数）。
  - **低带宽缩略图缓存与悬停懒加载**：`webui/internal/gallery/thumb.go` 支持 `GET /outputs/*?thumb=1`（图片缩放至最长边 `480px` JPEG Q80、视频调用 `srvor-subtitle` `GET /v1/media/thumbnail` 抽帧，均落盘 `.thumbs/` 并内置单飞并发去重），列表默认加载缩略图，悬停或点击再按需拉取原片播放。
  - 支持 `/outputs/*` `HTTP Range 206` 分片流畅播放与下载（`?download=1`）。
  - 支持单条/批量删除（同步清理磁盘文件与元数据）、打包压缩批量下载（`POST /api/gallery/batch-download`）以及独立免登录展映白名单分发（`GET /watch/redland/*`、`GET /watch/looking-at-you/*`）。
- **核心接口**：`GET/DELETE /api/gallery/*`、`POST /api/gallery/batch-{delete,download}`、`GET /outputs/*`（支持 `?thumb=1` / `?download=1`）、`GET /watch/{redland,looking-at-you}/*`。

### 菜单 10：API 接口与热改密钥（`/api-docs`）
- **定位与入口**：OpenAI 兼容接口文档与 API Key 热控制台 `/api-docs`（`api-docs.js`、`webui/internal/endpoints/`、`webui/internal/keys/`、`webui/internal/gateway/`）。
- **6 大模型统一鉴权网关（`/v1/*`）**：
  - 底层 `vLLM` / `vLLM-Omni` 端口未开启 `--api-key`；公网与第三方 SDK 统一通过 `:29104/v1/*` 接入，支持 `Authorization: Bearer <API_KEY>` 或 `X-API-Key: <API_KEY>` 常量时间校验。
  - `/api/endpoints` 同步聚合 `loras` 注册中心目录；`/v1/{t2i,i2i,image,video}/*` 网关支持自动校验与透传已启用的 `lora_id` 与 `lora_scale`。
  - 密钥存储于 `/mnt/data/srvor/webui/data/api_keys.json`（`0600`），通过界面或 `PUT /api/endpoints/keys` 修改后**毫秒级热生效**、旧 Key 立即返回 401，全程不重启 NPU 服务。

| 网关前缀 | 绑定后端 | 主要支持端点 |
| :--- | :--- | :--- |
| `/v1/llm/*` | `Qwen3.8-27B` (`:29101`) | `GET /v1/llm/models`、`POST /v1/llm/chat/completions` |
| `/v1/t2i/*` | `Z-Image-Turbo` (`:29103`) | `GET /v1/t2i/models`、`POST /v1/t2i/images/generations`（自动补齐 9 步/`0.0`） |
| `/v1/i2i/*` | `Qwen-Image-Edit` (`:29105`) | `GET /v1/i2i/models`、`POST /v1/i2i/images/edits` |
| `/v1/image/*` | `MiniMax-H3-Image` (`:29106`) | `GET /v1/image/models`、`POST /v1/image/images/{generations,edits}` |
| `/v1/video/*` | `MiniMax-H3` (`:29102`) | `GET /v1/video/{models,loras}`、`POST/GET/DELETE /v1/video/videos/*`、`POST /v1/video/videos/sync`（自动避让 NPU 7 音乐） |
| `/v1/music/*` | `YuE2-3B + SheetSage2` (`:29109`) | `GET /v1/music/{models,status,queue}`、`POST/GET/DELETE /v1/music/tasks/*`（含 `/content`、`/cancel`）、`POST /v1/music/{generations,plan,transcribe,audio/speech}` |

- **YuE2-3B 公网开放接口调用最佳实践**：
  - **探活与排队探测**：使用 `GET /v1/music/models` 或 `GET /v1/music/status`（毫秒级返回，含 `video_busy`/`npu7_active`/`queued_count`）。
  - **全曲生成推荐异步三步流**：`POST /v1/music/tasks` -> 轮询 `GET /v1/music/tasks/{id}` -> 下载 `GET /v1/music/tasks/{id}/content`（加 `?format=json` 可返回 Base64 与 ABC 乐谱），彻底免疫 `180s` 代理超时与 `socket hang up`。
  - **短烟测与同步调用**：同步 `/v1/music/generations` 若用于短烟测探针，请显式传 `"cot": "off"`、`"cfg_scale": 1.0`、`"max_new_tokens": 200`（NPU 7 空闲时约 `25–35s` 返回）；客户端断连时网关与服务端将立即安全中止推理并释放锁。

### 独立工坊：学生设计作业 AI 全链路视频工坊（`srvor-studio`）
- **定位与入口**：独立 Go 1.24 零第三方依赖应用（`127.0.0.1:29107 -> FRP :29105`，`studio/`）。
- **四步全链路技术架构**：
  - **Step 1（PDF 解析与多模态拆解）**：调用宿主机 `/usr/bin/pdftoppm` 与 `/usr/bin/pdftotext` 分页提取图文，由 `Qwen3.8-27B` 分批解析（≤8 页/批，自动关闭思考模式保结构化 JSON），支持局部框选裁切与节点编辑。
  - **Step 2（双引擎节点生图）**：默认 `Z-Image-Turbo`（9 步极速）或按节点切换 `Qwen-Image-Edit-2511`，内置 `NPU 5` 串行锁。
  - **Step 3（无声图生视频与抗干扰观测）**：对接 `MiniMax-H3`（21 步或 `fl2v_4step`），导出前零重编码剥离音轨，具备日志偏移防回跳、`expectedTqdmTotal` 过滤与排队 ETA 预估。
  - **Step 4（离线多轨精剪与防衰减混音导出）**：内置 16:9 预览舞台、**9 种 FFmpeg 4.2.4 兼容转场**（`none`/`fade_black`/`fade_white`/`crossfade`/`blur_fade`/`slide_{left,right,up,down}`，禁用 `xfade`）、**4 种离线合成配乐**（`guofeng_bamboo`/`modern_arch`/`nature_park`/`cinematic_epic`）、三轨防重叠字幕、三路 `amix` 防衰减混音（2 路 `1.9` / 3 路 `2.7` + 旁白闪避 `×0.55`）及 `1280×720@24fps` MP4 + SRT/ASS 导出。
- **核心接口**：`GET/POST/DELETE /api/projects/*`、`POST .../pdf`、`POST .../analyze`、`POST .../generate-{image,video}`、`POST .../editor/{sync-from-designs,auto-bgm,upload-clip,upload-bgm,upload-voiceover,export}`。

---

## 3. 模型权重盘点、源码结构与运维手册

### 3.1 权重资产与运行时目录（`/mnt/data/srvor/`）

| 模块 / 服务 | 权重 / 模型目录 | 物理体量与校验 | 运行脚本 / 服务单元 |
| :--- | :--- | :--- | :--- |
| `Qwen3.8-27B-w8a8` | `/mnt/data/srvor/weights/Qwen3.8-27B-w8a8` | `30.39 GB` (`10/10` safetensors) | `docker-compose.yml` (`srvor-llm`) |
| `Z-Image-Turbo` | `/mnt/data/srvor/weights/Z-Image-Turbo` | `32.90 GB` (`7/7` st, `1163` tensors) | `docker-compose.yml` (`srvor-z-image`) |
| `Qwen-Image-Edit-2511` | `/mnt/data/srvor/weights/Qwen-Image-Edit-2511` | `57.72 GB` (`10/10` st, `2856` tensors) | `srvor-z-image` 协驻 |
| `MiniMax-H3-Image` | `/mnt/data/srvor/weights/MiniMax-H3-Image` | `68.65 GB` (`14/14` st，去重软链) | `srvor-h3-image`（按需） |
| `MiniMax-H3` & `Turbo` | `/mnt/data/srvor/weights/MiniMax-H3` + `Minimax-h3-Turbo` | `210.33 GB` (`42/42` st) + `2.77 GB` (`2/2` LoRA) | `docker-compose.yml` (`srvor-h3-video`) |
| `YuE2-3B` & `SheetSage2` | `/mnt/data/srvor/weights/{YuE2-3B,YuE2-Vae,SheetSage2,MERT-v2-FullSong}` | `NPU 7` 协驻进程加载 | `music/start_yue2.sh` (`srvor-yue2`) |
| `srvor-subtitle` | `/mnt/data/srvor/subtitle/models/` (`faster-whisper-small`, `Depth-Anything-V2`, `RMBG-1.4`) + `models/lipsync/` (`scrfd_2.5g.onnx` `3.2M`, `wav2lip_gan_96.onnx` `139M`, `gfpgan_1.4.onnx` `325M`, 共 `467M`) | 纯 CPU INT8 / ONNX | `/etc/systemd/system/srvor-subtitle.service` |
| `srvor-voiceclone` | `/mnt/data/srvor/weights/voiceclone/` (`Seed-VC DiT`, `RMVPE`, `CAMPPlus`, `BigVGAN`, `HTDemucs`, `whisper-small`) | 纯 CPU 32 线程，库存 `/mnt/data/srvor/outputs/voices/` | `/etc/systemd/system/srvor-voiceclone.service` |
| `LoRA 适配权重库` | `/mnt/data/srvor/weights/loras/`（`catalog.json` + 4 底座目录） | 19 款已验证 PEFT LoRA（`t2i:6` / `i2i:5` / `image:4` / `video:4`） | WebUI `/api/loras` 动态加载校验 |

### 3.2 本地源码仓库结构（`KUNGONG/`）
- `webui/`：Go 1.24 后端（共 19 个包：`cmd/server`、`internal/{auth,config,endpoints,gallery,gateway,keys,loras,npu5,promptexpand,proxy,share,status,subtitle,tasks,telemetry,voiceclone,web}`，含 `gateway/video_npu7_mutex.go` 延迟队列与 `share/templates/watch_{redland,looking_at_you}.*` 展映页）、前端脚本（`core.js`、`chat.js`、`chat-attachments.js`、`doc-utils.js`、`media-reader.js`、`office-{word,sheet,ppt}.js`、`text-zip-reader.js`、`t2i.js`、`i2i.js`、`image.js`、`video.js`、`recast.js`、`music.js`、`voiceclone.js`、`gallery.js`、`api-docs.js`）、离线 `pdfjs-dist@4.10.38`、`Dockerfile`、`start_webui.sh`。
- `studio/`：独立工坊 Go 1.24 源码与部署脚本（`deploy/{srvor-studio.service,start_studio.sh}`）。
- `music/`：`YuE2-3B + SheetSage2` FastAPI 推理引擎（`engine.py`、`task_manager.py`、`server.py`、`test_music.py`、`start_yue2.sh`）。
- `subtitle/`：纯 CPU Whisper 字幕、3D 白模、AI 对口型与 MTV 合成引擎（`server.py`、`asr.py`、`lipsync.py`、`postprocess.py`、`renderer.py`、`mtv_composer.py`、`whitemodel.py`、`whitemodel_shader.py`、`media_analyzer.py`、`test_subtitle.py`、`test_whitemodel.py`）。
- `voiceclone/`：纯 CPU 声纹学习、TTS 克隆与歌声转换微服务（`engine.py`、`profiles.py`、`server.py`、`test_voiceclone.py`、`start_voiceclone.sh`）。
- `Records/`：部署验收文档（`deploy_progress.md`）与跨会话状态存档（`work_status.md`）。

### 3.3 构建、单测与运维常用命令

```bash
# 1. WebUI 本地检查、单测与 linux/arm64 交叉编译
cd webui && go vet ./... && go test -race -count=1 ./...
for f in internal/web/static/*.js; do node --check "$f"; done
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o srvor-webui ./cmd/server

# 2. Studio 工坊校验与交叉编译
cd studio && go vet ./... && go test -count=1 ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o srvor-studio ./cmd/studio

# 3. 音乐、字幕、白模与声音克隆微服务 Python 单元测试
python3 -m pytest music/test_music.py -v
python3 -m unittest subtitle/test_subtitle.py subtitle/test_whitemodel.py voiceclone/test_voiceclone.py

# 4. 宿主机日常巡检与发布（含 WebUI 无损空闲热更新守护）
bash /mnt/data/srvor/webui/start_webui.sh
nohup python3 /mnt/data/srvor/webui/apply_pending_update.py </dev/null >/dev/null 2>&1 &
tail -n 20 /mnt/data/srvor/logs/webui_pending_update.log
systemctl status frpc srvor-studio srvor-npu5-switchd srvor-subtitle srvor-voiceclone --no-pager
bash /mnt/data/srvor/scripts/switch_mode.sh status
npu-smi info
```

### 3.4 运维安全红线
1. **严禁写入 `/home` 分区**：宿主机 `/home` 已使用 `96%`，所有模型权重、缓存、日志、产物与备份严格落盘 `/mnt/data/srvor/`。
2. **严禁触碰 `NPU 0–3`**：所有新增容器与脚本严禁挂载 `/dev/davinci0..3` 或操作现网业务容器。
3. **重启前确认零活跃任务（或采用 `srvor-webui.next` 无损空闲热切）**：更新 `srvor-webui` 前务必确认 `/api/tasks` 中无 `queued`/`running` 任务，以免中断正在运行的视频/音乐/声纹克隆任务；`resume_video_jobs.json` 仅支持单镜上游视频无损续接，多镜 MTV 与同步音乐任务若仍在途，须将新二进制预传为 `/mnt/data/srvor/webui/srvor-webui.next` 并由 `/mnt/data/srvor/webui/apply_pending_update.py` 守护进程待两次确认 `ACTIVE == 0` 后自动原子切换重启。
4. **密钥与配置权限隔离**：`.env`、`api_keys.json` 及 `switch_token` 保持 `0600` 权限，严禁明文入库。
