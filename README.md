# SRVOR 昇腾多模态大模型综合实验台与独立全栈推理平台

**SRVOR** 是一套面向华为昇腾（Ascend）`Atlas 800I A2` 异构计算节点的独立全栈多模态大模型推理平台。系统部署于计算节点的 `NPU 4–7`（Neural Processing Unit，神经网络处理器）独立隔离栈，与现网生产业务所使用的 `NPU 0–3` 保持物理设备与容器层面彻底隔离。平台集成了 5 大多模态推理引擎、基于 Go 1.24 构建的 WebUI 综合实验台与统一鉴权网关（`srvor-webui`）、**独立纯 CPU 学生设计作业 AI 全链路视频工坊（`srvor-studio`）**、NPU 5 按需热切守护进程（`srvor-npu5-switchd`）、纯 CPU 异步硬字幕边车服务（`srvor-subtitle`），并通过公网 FRP（Fast Reverse Proxy，内网穿透反向代理）向外部客户端稳定提供服务。

---

## 1. 核心能力概览

- **学生设计作业 AI 全链路视频工坊（`srvor-studio`）**：独立四步向导应用（`127.0.0.1:29107` -> FRP `:29105`），打通作业图纸到成片全流程：
  - **Step 1（PDF 解析与多模态节点拆解）**：基于 `pdftoppm`/`pdftotext` 提取分页图文，调用 `Qwen3.8-27B` 分批解析（≤8 页/批，自动关闭思考模式保证结构化 JSON 输出），支持画布局部框选裁切参考图与右侧独立滚动节点提示词编辑；
  - **Step 2（双引擎节点生图）**：默认采用 `Z-Image-Turbo`（9 步极速出图），可按节点切换 `Qwen-Image-Edit-2511` 局部精修重绘，内置 NPU 5 共享串行信号量防止并发 OOM；
  - **Step 3（纯净无声图生视频与平滑进度观测）**：对接 `MiniMax-H3` 支持标准 21 步与 `fl2v_4step`（5 步 Turbo，推荐 `flow_shift=6`），导出前零重编码剥离音轨输出纯净无声片段，具备增量日志偏移防回跳、`expectedTqdmTotal` 抗干扰、阶段/总耗时 ETA（Estimated Time of Arrival，预计剩余时间）与排队等待预估；
  - **Step 4（离线多轨精剪与混音导出）**：内置 16:9 实时预览舞台、9 种兼容 FFmpeg 4.2.4 专业转场与一键批量应用、主标题/场景角标/解说字幕 3 轨防重叠泳道编辑、4 种离线自动合成配乐风格 + 手动配乐/旁白上传与浏览器麦克风录音三路防衰减混音，以及 `1280×720@24fps` MP4 与 SRT/ASS 字幕导出。
- **多模态对话与专业审图（`Qwen3.8-27B-w8a8`）**：支持文本推理、思考链（`reasoning_content`）、工具调用（Tool Calling）、27 层 ViT（Vision Transformer，视觉变换器）图像与 CAD（Computer-Aided Design，计算机辅助设计）图纸理解；WebUI `/chat` 页面内置离线 `pdfjs-dist@4.10.38` 双通道 PDF 解析，支持图文混合、仅文字或仅图像渲染及页码筛选。
- **常驻极速文生图（`Z-Image-Turbo`）**：常驻于 `NPU 5` 零 Offload（权重卸载）运行，支持 `1024×1024` 原生中文与英文指令秒级出图；网关层自动补齐 `num_inference_steps=9` 与 `guidance_scale=0.0` 防慢退化。
- **常驻图生图与语义编辑（`Qwen-Image-Edit-2511`）**：与 `Z-Image-Turbo` 同容器双常驻于 `NPU 5`，支持 1~4 张参考图语义编辑；WebUI 通过 `npu5` 共享串行信号量调度，避免并发显存溢出（OOM）。
- **按需 4K 超清绘图与精绘（`MiniMax-H3-Image`）**：默认处于零显存待命（`standby`）状态，可通过 WebUI 或 `POST /api/npu5/switch` 经 `srvor-npu5-switchd` 一键热切至 4K 模式，支持文生图与最多 16 张参考图多图编辑，并支持通过 `Qwen3.8-27B` 自动英文扩写提示词。
- **音视频生成与纯 CPU 硬字幕（`MiniMax-H3` + `srvor-subtitle`）**：运行于 `NPU 6–7` 双卡并行栈，支持文生音视频（`t2va`）、首尾帧生音视频（`fl2va`）与主体参考生音视频（`ref2va`），兼容 Turbo LoRA（Low-Rank Adaptation，低秩自适应）加速；可选开启纯 CPU 硬字幕烧录，基于 `faster-whisper small`（INT8 CPU）ASR（Automatic Speech Recognition，自动语音识别）与 VAD（Voice Activity Detection，语音活动检测）、`Qwen3.8` 校对翻译及 FFmpeg `Noto Sans CJK SC` 烧录中/英/双语硬字幕。
- **统一工作台与 OpenAI 兼容网关（`srvor-webui`）**：`0 NPU` 隔离容器提供 7 个独立功能页面（`/chat`、`/t2i`、`/i2i`、`/image`、`/video`、`/gallery`、`/api-docs`）以及 `/v1/*` 鉴权代理网关，支持 API Key 毫秒级热更新、SSE（Server-Sent Events，服务端推送事件）流式透传与异步任务进度观测。

---

## 2. 系统架构

### 2.1 总体拓扑与数据流向

```mermaid
flowchart TB
  subgraph Client["客户端接入层"]
    Browser["浏览器用户 (WebUI 7 菜单实验台)"]
    SDK["第三方 OpenAI SDK / HTTP 客户端"]
  end

  subgraph PublicFRP["公网 FRP 中转服务器 (47.103.55.200 / frp.liukun.com)"]
    FRPS["frps 0.67.0 (TCP/KCP :7000, Dashboard :17500)"]
    PubPorts["公网映射端口 (:29080 SSH / :29081 / :29101-:29105)"]
    FRPS --- PubPorts
  end

  subgraph AtlasHost["Atlas 800I A2 计算节点 (openEuler 22.03 aarch64)"]
    FRPC["frpc 0.72.0 (systemd frpc.service)"]

    subgraph ControlPlane["控制、网关与纯 CPU 边车层 (0 NPU)"]
      WebUI["srvor-webui (:29104, Go 1.24, FROM scratch)"]
      Studio["srvor-studio (127.0.0.1:29107 -> FRP :29105, Go 1.24, systemd)"]
      Switchd["srvor-npu5-switchd (127.0.0.1:29195, systemd)"]
      Subtitle["srvor-subtitle (127.0.0.1:29196, FastAPI + Whisper CPU)"]
    end

    subgraph NPU47["NPU 4-7 独立推理栈 (Ascend 910B4-1 64GB x 4)"]
      LLM["NPU 4: srvor-llm (:29101, Qwen3.8-27B-w8a8)"]
      NPU5Res["NPU 5 常驻: srvor-z-image (:29103) + 同容器 Qwen-Image-Edit (:29105)"]
      NPU5OD["NPU 5 按需热切: srvor-h3-image (:29106, MiniMax-H3-Image 4K)"]
      Video["NPU 6-7: srvor-h3-video (:29102, MiniMax-H3)"]
      NPU5Res -. "switchd 互斥热切" .-> NPU5OD
    end

    subgraph NPU03["NPU 0-3 现网生产红线区 (严禁触碰)"]
      Legacy["现有 MaaS / Qwen3-32B / DeepSeek-R1-70B / OCR (零设备挂载)"]
    end
  end

  Browser -->|"HTTP :29104 / :29105"| PubPorts
  SDK -->|"Bearer / X-API-Key :29104/v1/*"| PubPorts
  PubPorts -->|"FRP 加密多路复用隧道 :7000"| FRPC
  FRPC -->|"127.0.0.1:29104 (启用压缩)"| WebUI
  FRPC -->|"127.0.0.1:29107 (启用压缩)"| Studio
  FRPC -->|"127.0.0.1:29101..29103 直连"| LLM
  FRPC -->|"127.0.0.1:29102"| Video
  FRPC -->|"127.0.0.1:29103"| NPU5Res

  WebUI -->|"对话与提示词扩写"| LLM
  WebUI -->|"共享 npu5 串行锁"| NPU5Res
  WebUI -->|"4K 推理代理"| NPU5OD
  WebUI -->|"1800s 异步音视频队列"| Video
  WebUI -->|"白名单 Token 鉴权"| Switchd
  Switchd -->|"Docker 启停控制 NPU 5"| NPU5Res
  Switchd -->|"Docker 启停控制 NPU 5"| NPU5OD
  WebUI -->|"POST /v1/subtitles/burn"| Subtitle
  Subtitle -->|"文本校对与中英互译"| LLM
  Studio -->|"分批多模态解析 PDF"| LLM
  Studio -->|"共享 NPU 5 串行锁"| NPU5Res
  Studio -->|"NPU 6-7 串行图生视频"| Video
```

### 2.2 关键架构设计要点

1. **物理隔离与非特权容器基线**：
   - 所有新增容器均配置 `Privileged=false`、`CapAdd=None`、`SecurityOpt=[label=disable]` 与 `RestartCount=0`，设备挂载严格限定为 `/dev/davinci4..7`，绝不挂载 `/dev/davinci0..3`。
   - `srvor-webui` 基于 `FROM scratch` 构建单一静态二进制镜像，不挂载任何 NPU 设备节点，通过 `--network host` 与本地后端通信，降低攻击面与内存开销。
2. **NPU 5 同容器双常驻与按需互斥热切**：
   - `Ascend Driver 25.2.0` 在非特权模式下限制单张 `/dev/davinciX` 仅可由单个容器独占访问。为此，`Qwen-Image-Edit-2511`（`:29105`）作为同容器协驻进程运行于 `srvor-z-image` 容器内部，无需开启容器特权模式；同时 `srvor-webui` 内置 `npu5` 分组串行信号量（并发上限为 1），确保 `z_image`、`qwen_edit` 与 `image` 不会同时抢占 `NPU 5` HBM（High Bandwidth Memory，高带宽显存）。
   - 当用户需要 4K 超清绘图时，WebUI 通过 `srvor-npu5-switchd`（`127.0.0.1:29195`，纯 Python 标准库实现、`shell=False`、基于 `/mnt/data/srvor/webui/data/switch_token` 文件鉴权）在 `dual-resident` 与 `h3-image-4k` 两种模式间安全切换。
3. **统一鉴权网关与毫秒级热改 Key**：
   - 底层 `vLLM` / `vLLM-Omni` 推理端口（`29101`、`29102`、`29103`、`29105`、`29106`）未开启 `--api-key` 校验；公网与第三方接入建议统一访问 `:29104/v1/*` 网关路径。
   - 网关使用 `Authorization: Bearer <API_KEY>` 或 `X-API-Key: <API_KEY>` 进行常量时间（Constant-time）哈希校验，密钥持久化存储于 `/mnt/data/srvor/webui/data/api_keys.json`（权限 `0600`），通过 WebUI「API 接口」页或 `PUT /api/endpoints/keys` 修改后毫秒级热生效，无需重启任何 NPU 推理服务。
4. **`srvor-studio` 零端口冲突与纯 CPU 宿主机协同**：
   - 宿主机 `0.0.0.0:29105` 已由 `Qwen-Image-Edit-2511` 占用供本机内网调用；`srvor-studio` 监听本机 `127.0.0.1:29107`，经 FRP `srvor-studio-29105`（`127.0.0.1:29107 -> 公网 :29105`）对外提供服务，实现零端口冲突。
   - 以纯 CPU `systemd` 服务形态运行（显式置空 `CUDA_VISIBLE_DEVICES=` 与 `ASCEND_RT_VISIBLE_DEVICES=`），零第三方 Go 依赖，直接复用宿主机原生 `/usr/bin/pdftoppm`、`/usr/bin/pdftotext`、`/usr/bin/ffmpeg`（`4.2.4`）、`/usr/bin/ffprobe` 与 `/usr/share/fonts/google-noto-cjk`（`Noto Sans CJK SC`）完成离线 PDF 解析、硬字幕烧录与成片渲染。

---

## 3. 服务器与网络拓扑信息

### 3.1 计算节点：Atlas 800I A2 昇腾服务器

| 配置项 | 实测参数 | 说明 |
| :--- | :--- | :--- |
| **主机名 / 架构** | `localhost.localdomain` / `aarch64` | 华为 Kunpeng 920 5250（4 Socket，192 逻辑核，8 NUMA 节点：`0-23` 至 `168-191`） |
| **操作系统与内核** | `openEuler 22.03 LTS` | 内核 `5.10.0-60.139.0.166.oe2203.aarch64` |
| **系统内存** | `1.0 TiB` RAM / `4.0 GiB` Swap | 全栈 4 常驻引擎运行时可用内存约 `196–200 GiB` |
| **加速卡型号与数量** | `8 × Ascend 910B4-1`（单卡 `64 GB` HBM） | `Driver 25.2.0`（`ascendhal 7.35.23`，`Innerversion V100R001C21SPC008B208`） |
| **宿主机网卡 IP** | `enp189s0f1`: `192.168.100.4/24`<br>`enp189s0f2`: `192.168.1.120/24`<br>`enp189s0f3`: `10.69.76.4/24` | 默认使用 `10.69.76.4` 作为容器 HCCL（Huawei Collective Communication Library，华为集合通信库）通信 IP（`HCCL_IF_IP`） |
| **系统与数据盘** | `/` (`69G`, 25%) · `/home` (`364G`, 96%)<br>`/data` (`3.5T NVMe`, 60%) · `/mnt/data` (`3.5T NVMe`, 12%) | **SRVOR 全栈独占 `/mnt/data/srvor/`**（已用 `410G`，余量 `3.1T`）；**严禁向 `/home` 写入数据** |
| **SSH 接入方式** | `ssh -p 29080 root@47.103.55.200` | 本地 `~/.ssh/config` 别名 `kungong-srv`（私钥 `~/.ssh/id_ed25519_kungong`） |

#### NPU 0–7 硬件分配与 CPU 绑核策略

| 卡号 | PCIe Bus ID | 归属服务 / 业务 | CPU 绑核 (`cpuset`) | 稳态显存占用 / 备注 |
| :--- | :--- | :--- | :--- | :--- |
| `NPU 0–3` | `0000:C1/C2/81/82:00.0` | **现网生产业务**（`qwen3-32b`、`deepseek-r1-70b`、OCR 等） | — | `61.3G / 61.1G / 56.4G / 19.2G`，**严禁触碰** |
| `NPU 4` | `0000:01:00.0` | `srvor-llm`（`Qwen3.8-27B-w8a8`） | `0-11` | `~56.9–57.8 GB / 64 GB` |
| `NPU 5` | `0000:02:00.0` | `srvor-z-image` + 同容器 `Qwen-Image-Edit`（按需热切 `srvor-h3-image`） | `12-23` | 双常驻 `~50.1–52.9 GB / 64 GB`（余量 `~11–15 GB`） |
| `NPU 6–7` | `0000:41:00.0` · `0000:42:00.0` | `srvor-h3-video`（`MiniMax-H3` 2P 并行） | `48-71` | 空闲 `~15.5–19.5 GB/卡`（推理峰值 `~31.1 GB/卡`） |

### 3.2 公网 FRP 中转服务器（`frps` + `frpc`）

| 项目 | 服务端 (`frps`) | 客户端 (`frpc`) |
| :--- | :--- | :--- |
| **节点标识** | `47.103.55.200` / `frp.liukun.com`（主机名 `iZuf6dr7cp0xgvfe9bao17Z`） | Atlas 800I A2 宿主机（`localhost.localdomain`） |
| **硬件与系统** | `2 vCPU Intel Xeon Platinum` (`x86_64`) / `1.7 GiB` RAM + `2.0 GiB` Swap / `40G` 磁盘<br>`Debian GNU/Linux 11 (bullseye)`（内核 `5.10.0-15-amd64`） | `openEuler 22.03 LTS` (`aarch64`) |
| **软件版本与服务** | `/usr/local/bin/frps` **`v0.67.0`**（`frps.service`，`LimitNOFILE=1048576`） | `/usr/local/bin/frpc` **`v0.72.0`**（`frpc.service`） |
| **配置文件路径** | `/etc/frp/frps.toml` | `/etc/frp/frpc.toml` |
| **SSH 运维接入** | `ssh sy_frp_server`（`root@frp.liukun.com:22`） | 经隧道 `ssh -p 29080 root@47.103.55.200` |

- **FRP 服务端关键配置（`/etc/frp/frps.toml`）**：
  - 隧道监听：`bindPort = 7000`、`kcpBindPort = 7000`、`auth.method = "token"`、`auth.token = "<REDACTED>"`；泛解析域名 `subDomainHost = "frp.syhsgis.com"`。
  - HTTP/HTTPS 中转：`vhostHTTPPort = 8080`、`vhostHTTPSPort = 8443`（宿主机 `80`/`443` 由 Caddy 托管并内部转发）。
  - 长推理防断连与自愈：`transport.tcpKeepalive = 7200`、`vhostHTTPTimeout = 3600`（防止长时大模型/视频推理 60 秒超时 504 断连）、`custom404Page = "/etc/frp/custom_404.html"`（提供自动探活平滑重连页）。
  - 控制台面板：`webServer.addr = "0.0.0.0"`、`webServer.port = 17500`、`webServer.user = "Sy"`、`webServer.password = "<REDACTED>"`。
- **FRP 客户端传输优化（`/etc/frp/frpc.toml`）**：
  - `serverAddr = "47.103.55.200"`、`serverPort = 7000`、`loginFailExit = false`、`transport.tcpMux = true`、`transport.poolCount = 5`、`transport.tcpMuxKeepaliveInterval = 30`、`transport.heartbeatInterval = 20`、`transport.heartbeatTimeout = 90`。

#### 公网与本地端口映射总表

| 代理 / 服务名称 | 协议类型 | 宿主机监听 (`localIP:localPort`) | 公网入口 (`47.103.55.200:remotePort`) | 对应后端服务 / 说明 |
| :--- | :--- | :--- | :--- | :--- |
| `oula-AI` | TCP | `127.0.0.1:22` | `:29080` | Atlas 800I A2 SSH 远程运维 |
| `oula-8081` | TCP | `127.0.0.1:8081` | `:29081` | 现网 `nginx-aibigmodel` 入口 |
| `srvor-qwen-29101` | TCP | `127.0.0.1:29101` | `:29101` | `srvor-llm`（`Qwen3.8-27B` 直连端口，无 API Key） |
| `srvor-h3-video-29102` | TCP | `127.0.0.1:29102` | `:29102` | `srvor-h3-video`（`MiniMax-H3` 音视频直连端口，无 API Key） |
| `srvor-h3-image-29103` | TCP | `127.0.0.1:29103` | `:29103` | `srvor-z-image`（`Z-Image-Turbo` 直连端口，保留原代理命名） |
| `srvor-webui-29104` | TCP (压缩) | `127.0.0.1:29104` | `:29104` | **`srvor-webui` 实验台与 `/v1/*` 统一鉴权网关（推荐主入口）** |
| `srvor-studio-29105` | TCP (压缩) | `127.0.0.1:29107` | `:29105` | **`srvor-studio` 学生设计作业 AI 全链路视频工坊公网入口** |
| — | HTTP | `0.0.0.0:29105` | 未单独映射（经 `:29104/v1/i2i`） | `Qwen-Image-Edit-2511`（仍保留宿主机内网 `:29105`，供 `webui`/`studio` 本机调用） |
| — | HTTP | `0.0.0.0:29106` | 未单独映射（经 `:29104/v1/image`） | `srvor-h3-image`（`MiniMax-H3-Image` 4K 按需服务） |
| — | HTTP | `127.0.0.1:29195` | 仅本机回环 | `srvor-npu5-switchd`（NPU 5 白名单模式切换守护） |
| — | HTTP | `127.0.0.1:29196` | 仅本机回环 | `srvor-subtitle`（纯 CPU 硬字幕烧录边车） |

---

## 4. 核心服务与大模型推理配置

### 4.1 全栈服务运行清单

| 服务 / 容器名 | 运行载体与镜像 | 监听端口 | `MASTER_PORT` | 硬件绑定 | 状态 / 调度方式 | 日志文件 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| `srvor-llm` | Docker `quay.io/ascend/vllm-omni:v0.28.0` | `:29101` | `29691` | `NPU 4` | 常驻 (`all-resident`) | `/mnt/data/srvor/logs/qwen38.log` |
| `srvor-z-image` | Docker `quay.io/ascend/vllm-omni:v0.28.0` | `:29103` | `29698` | `NPU 5` | 常驻 (`dual-resident`) | `/mnt/data/srvor/logs/z_image.log` |
| `srvor-qwen-edit` | 协驻于 `srvor-z-image`（或独立 Compose） | `:29105` | `29699` | `NPU 5` | 常驻 (`dual-resident`) | `/mnt/data/srvor/logs/qwen_edit.log` |
| `srvor-h3-image` | Docker `quay.io/ascend/vllm-omni:v0.28.0` | `:29106` | `29698` | `NPU 5` | 按需热切 (`h3-image-4k`) | `/mnt/data/srvor/logs/h3_image.log` |
| `srvor-h3-video` | Docker `quay.io/ascend/vllm-omni:v0.28.0` | `:29102` | `29697` | `NPU 6–7` | 常驻 (`all-resident`) | `/mnt/data/srvor/logs/h3_video.log` |
| `srvor-webui` | Docker `srvor-webui:latest` (`FROM scratch`) | `:29104` | — | `0 NPU` | 常驻 (`unless-stopped`) | `docker logs srvor-webui` |
| `srvor-studio` | Systemd `srvor-studio.service` (Go 1.24 静态二进制) | `127.0.0.1:29107`（FRP `:29105`） | — | 纯 CPU (`0 NPU`) | 常驻 (`active`) | `journalctl -u srvor-studio` |
| `srvor-npu5-switchd` | Systemd `srvor-npu5-switchd.service` | `127.0.0.1:29195` | — | `0 NPU` | 常驻守护 (`active`) | `journalctl -u srvor-npu5-switchd` |
| `srvor-subtitle` | Systemd `srvor-subtitle.service` (Python 3.13) | `127.0.0.1:29196` | — | 纯 CPU | 常驻边车 (`active`) | `journalctl -u srvor-subtitle` |

### 4.2 大模型权重资产清单（`/mnt/data/srvor/weights/`）

| 权重目录 | 逻辑大小 / 物理占用 | 校验信息 | 对应服务 |
| :--- | :--- | :--- | :--- |
| `Qwen3.8-27B-w8a8` | `30.39 GB` / `du 29G` | `10/10` safetensors (`25` 文件) | `srvor-llm` (`NPU 4`) |
| `Z-Image-Turbo` | `32.90 GB` / `du 31G` | `7/7` safetensors (`33` 文件, `1163` tensors) | `srvor-z-image` (`NPU 5`) |
| `Qwen-Image-Edit-2511` | `57.72 GB` / `du 54G` | `10/10` safetensors (`36` 文件, `2856` tensors) | `srvor-qwen-edit` (`NPU 5`) |
| `MiniMax-H3` | `210.33 GB` / `du 196G` | `42/42` safetensors (`101` 文件, `3775` tensors) | `srvor-h3-video` (`NPU 6–7`) |
| `MiniMax-H3-Image` | `68.65 GB` / `du 64G` | `14/14` safetensors（软链去重复用 `MiniMax-H3/FL2VA/text_encoder`） | `srvor-h3-image` (`NPU 5` 按需) |
| `Minimax-h3-Turbo` | `2.77 GB` / `du 2.6G` | `minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors`（4 步）<br>`minimax_h3_ref2v_turbo_8step_v1.0_768p_bf16.safetensors`（8 步） | `srvor-h3-video` 热挂载 LoRA |

### 4.3 Ascend 容器通用环境变量与推理参数调优

- **容器统一安全与通信基线**（`/mnt/data/srvor/compose/docker-compose.yml`）：
  - 容器通用配置：`--network host`、`--ipc=host`、`--security-opt label=disable`、`--restart unless-stopped`，挂载宿主机 `/usr/local/Ascend/{driver,firmware,add-ons}`、`/etc/ascend_install.info`、`/usr/local/dcmi`、`/usr/local/{sbin,bin}/npu-smi`、`/etc/hccn.conf` 为只读（`:ro`），并将 `/mnt/data/srvor/cache/<model>/{vllm,torch,ascend,triton}` 持久化映射至容器内缓存目录。
  - 通用环境变量（`x-env-common`）：`MASTER_ADDR=127.0.0.1`、`HCCL_IF_IP=10.69.76.4`、`LD_PRELOAD=/usr/lib/aarch64-linux-gnu/libjemalloc.so.2`、`TASK_QUEUE_ENABLE=1`、`PYTORCH_NPU_ALLOC_CONF=expandable_segments:True`、`HCCL_OP_EXPANSION_MODE=AIV`、`HCCL_CONNECT_TIMEOUT=7200`、`HCCL_BUFFSIZE=512`、`OMP_NUM_THREADS=1`、`OMP_PROC_BIND=false`、`VLLM_WORKER_MULTIPROC_METHOD=spawn`、`TZ=Asia/Shanghai`。

- **各引擎关键启动与补丁配置**：
  1. **`srvor-llm`（`Qwen3.8-27B-w8a8`）**：启用 `--quantization ascend`、`--gpu-memory-utilization 0.88`、`--max-model-len 32768`、`--max-num-batched-tokens 8192`、`--max-num-seqs 24`、`--reasoning-parser qwen3`、`--enable-auto-tool-choice --tool-call-parser qwen3_coder`、`--async-scheduling`、MTP（Multi-Token Prediction，多词元预测）投机解码（`{"method":"mtp","num_speculative_tokens":2}`）、`FULL_DECODE_ONLY` 图捕获（sizes `[3,6,12,24,48,72]`）以及 `--mm-encoder-tp-mode data` 多模态支持。
  2. **`srvor-z-image`（`Z-Image-Turbo`）**：单卡常驻零 Offload，设置 `--default-sampling-params '{"0":{"num_inference_steps":9,"guidance_scale":0.0}}'`、`--init-timeout 1800`、`--stage-init-timeout 1800`。
  3. **`srvor-qwen-edit`（`Qwen-Image-Edit-2511`）**：启用 `--enable-layerwise-offload` 以与 `Z-Image-Turbo` 共享 `NPU 5` `64 GB` HBM。
  4. **`srvor-h3-image`（`MiniMax-H3-Image` 4K）**：挂载补丁目录 `/mnt/data/srvor/patches/vllm-omni-h3-image/vllm_omni:/vllm-workspace/vllm-omni/vllm_omni:ro`；1P 模式下使用 `--enable-distributed-layerwise-offload --dlo-no-use-allgather`。
  5. **`srvor-h3-video`（`MiniMax-H3` 2P）**：容器启动时幂等应用 `/mnt/data/srvor/patches/Minimax-H3-Optimization/` 下两份补丁（`vllm-omni-h3-optimization-full-v0.28.0.patch` 已修复 `enable_cache_for_minimax_h3` 双 DiT 刷新漏掉 `transformers_ref` 的 Bug 与 `vllm-omni-h3-res-multistep-v0.28.0.patch`）；启用 `--num-gpus 2 --usp 2 --ring 1 --text-encoder-tp-size 2`（USP，Unified Sequence Parallel，统一序列并行）、`--quantization int8`、分布式逐层卸载（DLO）、VAE（Variational Autoencoder，变分自编码器）Tile 并行（`--vae-parallel-mode tile --vae-use-tiling --vae-patch-parallel-size 2`）、防液化平衡版稀疏注意力（`--diffusion-attention-config '{"default":{"backend":"RAINFUSION_ATTN","block_sparse":{"sparsity":0.55,"start_step":5,"end_step":2}}}'`）与保守 `Cache-DiT` 缓存（`--cache-backend cache_dit --cache-config '{"Fn_compute_blocks":2,"Bn_compute_blocks":1,"max_warmup_steps":6,"residual_diff_threshold":0.10,"max_continuous_cached_steps":1}'`），设置 `VLLM_OMNI_VIDEO_SYNC_TIMEOUT=1800`、`VLLM_OMNI_ASYNC_OUTPUT_TIMEOUT=1800`。
  6. **Compose 6 种部署 Profile（含 4 卡兜底）**：`all-resident`（默认 `1+1+2` 常驻）、`qwen-edit`、`h3-image-4k`、`video-4p`（4 卡视频）、`image-4p`（4 卡 4K 图像，端口 `29103`）、`llm-4p`（4 卡 `TP=4`、`max-model-len 131072`、`HCCL_BUFFSIZE=1024`）。

---

## 5. WebUI、API 网关与纯 CPU 硬字幕边车配置

### 5.1 `srvor-webui`（Go 1.24 零 NPU 控制面）

WebUI 静态编译后打包至 `FROM scratch` 镜像，监听 `0.0.0.0:29104`，提供 7 个独立页面路由：`/chat`（多模态对话与离线 PDF 读取）、`/t2i`（极速文生图）、`/i2i`（图生图编辑）、`/image`（按需 4K 文生/多图编辑）、`/video`（音视频生成与硬字幕）、`/gallery`（作品画廊持久化归档）及 `/api-docs`（3 个能力 Tab 分组并支持 `?tab=` URL 记忆）。

#### WebUI 运行时环境变量配置（`/mnt/data/srvor/webui/.env` 与 `start_webui.sh`）

| 变量名 | 默认值 / 线上值 | 说明 |
| :--- | :--- | :--- |
| `WEBUI_LISTEN_ADDR` | `0.0.0.0:29104` | Web 服务监听地址与端口 |
| `WEBUI_ACCESS_KEY` / `WEBUI_SESSION_SECRET` | `<REDACTED>` | 登录口令（`>=8` 位）与签名密钥，宿主机 `.env` 权限 `0600` |
| `WEBUI_COOKIE_SECURE` | `false` | HTTP/FRP 穿透场景关闭 Secure Cookie 标记 |
| `SRVOR_LLM_URL` / `SRVOR_VIDEO_URL` | `http://127.0.0.1:29101` / `:29102` | `Qwen3.8-27B` 与 `MiniMax-H3` 后端地址 |
| `SRVOR_Z_IMAGE_URL` / `SRVOR_QWEN_EDIT_URL` / `SRVOR_IMAGE_URL` | `http://127.0.0.1:29103` / `:29105` / `:29106` | NPU 5 常驻文生图、图生图与按需 4K 服务地址（`start_webui.sh` `-e` 显式覆写） |
| `SRVOR_SUBTITLE_URL` / `SRVOR_SWITCHD_URL` | `http://127.0.0.1:29196` / `127.0.0.1:29195` | 硬字幕边车与 NPU 5 切换守护服务地址 |
| `SRVOR_SWITCH_TOKEN_PATH` | `/app/data/switch_token` | 宿主机映射自 `/mnt/data/srvor/webui/data/switch_token` |
| `WEBUI_OUTPUTS_DIR` / `WEBUI_DATA_DIR` / `WEBUI_LOGS_DIR` | `/app/outputs` · `/app/data` · `/app/logs` | 分别挂载宿主机 `/mnt/data/srvor/{outputs,webui/data,logs(:ro)}` |
| `SRVOR_TURBO_FL2V_PATH` / `SRVOR_TURBO_REF2V_PATH` | `/mnt/data/srvor/weights/Minimax-h3-Turbo/*.safetensors` | 首尾帧（4 步）与参考视频（8 步）Turbo LoRA 默认路径 |
| `WEBUI_STATUS_TIMEOUT_MS` / `WEBUI_SUBTITLE_TIMEOUT_S` | `2000` (ms) / `300` (s) | 健康探测超时与字幕烧录超时 |
| `WEBUI_IMAGE_TIMEOUT_S` / `WEBUI_VIDEO_TIMEOUT_S` / `WEBUI_MAX_UPLOAD_MB` | `600` (s) / `1800` (s) / `64` (MB) | 图像、视频任务超时与单次请求体最大上传限制 |

#### API 网关与统一代理接口

| 路由前缀 / 接口 | 鉴权方式 | 功能说明 |
| :--- | :--- | :--- |
| `/v1/llm/*` · `/v1/t2i/*` · `/v1/i2i/*` · `/v1/image/*` · `/v1/video/*` | `Authorization: Bearer <API_KEY>` 或 `X-API-Key` | 5 大模型 OpenAI 兼容鉴权反向代理；`/v1/t2i/images/generations` 自动补齐 9 步/`guidance_scale=0.0`，`/v1/image/images/generations` 支持自动英文扩写，SSE 零缓冲透传 |
| `GET /healthz` | 无鉴权 | WebUI 进程健康探针（返回 `{"ok":true}`） |
| `POST /api/auth/login` · `POST /api/auth/logout` · `GET /api/auth/session` | 口令登录 / Cookie | 浏览器会话鉴权管理 |
| `GET /api/status` · `GET /api/npu5/status` · `POST /api/npu5/switch` | 登录态 / `X-Access-Key` / `Bearer` | 五大模型实时探测与 NPU 5 模式白名单切换（`dual-resident` / `h3-image-4k`） |
| `GET /api/endpoints` · `PUT /api/endpoints/keys` | 登录态 / `X-Access-Key` / `Bearer` | 查询网关文档与当前密钥；热更新或随机重置 `llm/t2i/i2i/image/video/webui` 密钥 |
| `POST /api/chat/completions` · `POST /api/prompt/expand` | 登录态 / `X-Access-Key` / `Bearer` | WebUI 对话代理与中文提示词自动英文扩写 |
| `POST /api/{t2i,i2i,images,videos}/tasks` · `GET/DELETE /api/tasks/*` | 登录态 / `X-Access-Key` / `Bearer` | 异步任务提交、日志进度（tqdm）与 ETA 追踪、队列取消与归档删除 |
| `GET/DELETE /api/gallery/*` · `POST /api/gallery/batch-{delete,download}` · `/outputs/*` | 登录态 / `X-Access-Key` / `Bearer` | 媒体资产检索、批量删除、打包下载与 Range 206 视频流式播放 |

### 5.2 `srvor-subtitle`（纯 CPU 硬字幕边车服务）

- **服务定位**：由 systemd 托管（`/etc/systemd/system/srvor-subtitle.service`），监听 `127.0.0.1:29196`；显式置空 `CUDA_VISIBLE_DEVICES=` 与 `ASCEND_RT_VISIBLE_DEVICES=`，彻底不占用任何 NPU 显存。
- **核心流水线**：
  1. `ffprobe` 检测音轨并由 `ffmpeg` 提取 16kHz 单声道 WAV；
  2. `faster-whisper small`（INT8 纯 CPU 量化，模型离线落盘 `/mnt/data/srvor/subtitle/models/faster-whisper-small/`，`SUBTITLE_CPU_THREADS=12`）结合 VAD 与幻觉过滤生成词级时间戳；
  3. 调用本地 `Qwen3.8-27B`（`SUBTITLE_LLM_URL=http://127.0.0.1:29101`）执行同音错别字校对与中英互译（异常时自动回退 ASR 原文，保障任务不中断）；
  4. 按画面宽高自适应生成 ASS 字幕（`Noto Sans CJK SC` 字体），调用系统 `/usr/bin/ffmpeg`（`4.2.4`，`libx264 -preset fast -crf 18`，`SUBTITLE_FFMPEG_THREADS=8`，音频 `-c:a copy`）烧录硬字幕。
- **接口与环境**：`GET /healthz`（返回设备、模型加载状态与线程数）、`POST /v1/subtitles/burn`（接收 `video`、`langs`=`zh`/`en`/`zh,en`、`prompt`，静音或无人声返回 `{"status":"no_speech"}` 并由 WebUI 保留原始视频）。

### 5.3 `srvor-studio`（学生设计作业 AI 全链路视频工坊）

- **四步全链路与混音/转场机制**：
  - **四步流水线**：Step 1（PDF 分页渲染提取 + `Qwen3.8-27B` 多模态分批解析 + 局部框选裁切）、Step 2（默认 `Z-Image-Turbo` / 可选 `Qwen-Image-Edit-2511`，共享 `NPU 5` 串行信号量）、Step 3（`MiniMax-H3` 标准 21 步 / `fl2v_4step` 5 步，零重编码剥离音轨输出无声片段，`NPU 6–7` 独占串行锁与抗干扰日志进度追踪）、Step 4（离线多轨精剪与 MP4 + SRT/ASS 导出）。
  - **9 种 FFmpeg 4.2.4 兼容转场**（禁用 `xfade`）：`none`（硬切）、`fade_black`（黑场淡入淡出）、`fade_white`（闪白过渡）、`crossfade`（叠化）、`blur_fade`（高斯模糊叠化）以及 `slide_left` / `slide_right` / `slide_up` / `slide_down`（4 向推拉滑入）。
  - **4 种离线自动配乐风格与三路防衰减混音**：基于 `ffmpeg` 原生滤镜合成 `guofeng_bamboo`（东方雅韵·竹韵轻音）、`modern_arch`（现代建筑·极简钢琴）、`nature_park`（生态景观·自然舒缓）、`cinematic_epic`（宏大鸟瞰·电影氛围）；导出时自动对配乐、上传/录音旁白（支持 `adelay` 延迟）与片段原声执行三路 `amix` 混音，并在存在旁白时自动压低配乐音量（`×0.55`）及补回 FFmpeg 4.2.4 `amix` 衰减增益（2 路 `1.9` / 3 路 `2.7`）。

#### `srvor-studio` 运行时环境变量配置（`/mnt/data/srvor/studio/.env`）

| 变量名 | 默认值 / 线上值 | 说明 |
| :--- | :--- | :--- |
| `STUDIO_LISTEN_ADDR` | `127.0.0.1:29107` | 本机监听地址（经 FRP `:29105` 对外暴露） |
| `STUDIO_USERNAME` | `admin` | 登录管理用户名 |
| `STUDIO_PASSWORD` / `STUDIO_SESSION_SECRET` | `<REDACTED>` | 登录口令与 HMAC-SHA256 Cookie 签名密钥，宿主机 `.env` 权限 `0600` |
| `STUDIO_COOKIE_SECURE` | `false` | HTTP/FRP 穿透场景关闭 Secure Cookie 标记 |
| `STUDIO_DATA_DIR` / `STUDIO_LOGS_DIR` | `/mnt/data/srvor/studio/data` · `/mnt/data/srvor/logs` | 项目资产持久化目录与模型日志只读观测目录 |
| `STUDIO_PDFTOPPM_BIN` / `STUDIO_PDFTOTEXT_BIN` | `/usr/bin/pdftoppm` · `/usr/bin/pdftotext` | 宿主机原生 PDF 转 PNG 与分页文本提取工具 |
| `STUDIO_FFMPEG_BIN` / `STUDIO_FFPROBE_BIN` | `/usr/bin/ffmpeg` · `/usr/bin/ffprobe` | 宿主机原生音视频合成、转场、混音与探测工具（`4.2.4`） |
| `STUDIO_FONT_DIR` | `/usr/share/fonts/google-noto-cjk` | 中文字体目录（`Noto Sans CJK SC`） |
| `SRVOR_LLM_URL` / `SRVOR_Z_IMAGE_URL` / `SRVOR_QWEN_EDIT_URL` / `SRVOR_VIDEO_URL` | `http://127.0.0.1:29101` / `:29103` / `:29105` / `:29102` | 后端 4 个推理引擎本机直连地址 |
| `SRVOR_TURBO_FL2V_PATH` | `/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors` | 首尾帧 4 步 Turbo LoRA 权重路径 |
| `STUDIO_{LLM,IMAGE,VIDEO,EXPORT}_TIMEOUT_S` / `STUDIO_MAX_UPLOAD_MB` | `600` / `600` / `1800` / `900` / `256` | 各阶段超时与最大上传体积限制（默认内置兜底） |

#### `srvor-studio` 核心 REST API 路由

| 路由 | 鉴权方式 | 功能说明 |
| :--- | :--- | :--- |
| `GET /healthz` · `GET /api/auth/me` · `POST /api/auth/{login,logout}` | 公开 / Cookie | 服务健康探针与 HttpOnly Cookie 会话认证 |
| `GET/POST /api/projects` · `GET/PUT/DELETE /api/projects/{id}` | 登录态 Cookie | 项目列表、创建、读取、重命名与清理删除 |
| `POST /api/projects/{id}/pdf` · `POST /api/projects/{id}/analyze` | 登录态 Cookie | 上传解析 PDF 页面图文、提交 Qwen3.8 多模态异步解析 |
| `PUT /api/projects/{id}/designs` · `POST .../designs/{nodeId}/{crop,upload-ref}` · `PUT .../active` | 登录态 Cookie | 编辑节点提示词、画布框选裁切、上传参考图与切换定稿资产 |
| `POST .../designs/{nodeId}/generate-{image,video}` · `POST .../generate-{images,videos}-batch` | 登录态 Cookie | 单节点或批量提交生图（默认 `z_image`）与无声图生视频任务 |
| `POST .../editor/{sync-from-designs,auto-bgm,upload-clip,upload-bgm,upload-voiceover,export}` · `PUT .../editor` | 登录态 Cookie | 同步视频/三轨字幕/自动配乐、上传剪辑/配乐/旁白、保存工程与导出 MP4 |
| `GET /api/tasks` · `GET /api/tasks/{taskId}` · `POST /api/tasks/{taskId}/cancel` · `GET /media/{projectId}/{path...}` | 登录态 Cookie | 异步队列进度/ETA 查询、任务取消与项目受控媒体文件访问 |

---

## 6. 目录结构与运维手册

### 6.1 仓库与服务端目录映射

- **本地代码库（`/Users/gemini/Projects/Own/KUNGONG/`）**：
  - `webui/`：Go 1.24 后端源码（`cmd/server`、`internal/{auth,config,endpoints,gallery,gateway,keys,npu5,promptexpand,proxy,status,subtitle,tasks,web}`）、前端静态资源与离线 `pdfjs-dist@4.10.38`、`Dockerfile`、`start_webui.sh`。
  - `studio/`：Go 1.24 零第三方依赖独立工坊源码（`cmd/studio`、`internal/{ai,auth,config,editor,pdf,server,storage,tasks,web}`）、纯 CPU 部署单元与脚本（`deploy/{srvor-studio.service,start_studio.sh}`）。
  - `subtitle/`：FastAPI 纯 CPU 硬字幕边车源码（`server.py`、`asr.py`、`postprocess.py`、`renderer.py`、`test_subtitle.py`、`srvor-subtitle.service`、`start_subtitle.sh`）。
  - `Records/`：部署终验看板（`deploy_progress.md`）与跨会话状态存档（`work_status.md`）。
- **远端宿主机运行根目录（`/mnt/data/srvor/`）**：
  - `compose/docker-compose.yml`（6 Profiles 编排）、`scripts/`（`start_*.sh`、`switch_mode.sh`、`npu5_switchd.py`）、`patches/`（`Minimax-H3-Optimization` 与 `vllm-omni-h3-image`）、`weights/`（6 组权重）、`cache/`、`webui/`、`.env`、`data/{api_keys.json,switch_token}`、`studio/{srvor-studio,.env,data/,logs/}`、`subtitle/`、`outputs/{images,videos}`、`logs/`、`backups/`。

### 6.2 构建、发布与日常巡检命令

```bash
# 1. WebUI 本地静态检查、单测与 linux/arm64 交叉编译
cd webui && go vet ./... && go test ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o srvor-webui ./cmd/server
# 上传产物后在 Atlas 宿主机重建非特权容器（建议先备份至 /mnt/data/srvor/backups/）
bash /mnt/data/srvor/webui/start_webui.sh

# 2. srvor-studio 本地全量校验、交叉编译与纯 CPU 服务发布
cd studio && go vet ./... && go test -count=1 ./...
for f in internal/web/static/*.js; do node --check "$f"; done
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags="-s -w" -o srvor-studio ./cmd/studio
# 上传二进制与 deploy/{srvor-studio.service,start_studio.sh} 至 /mnt/data/srvor/studio/ 后执行：
bash /mnt/data/srvor/studio/start_studio.sh

# 3. 硬字幕边车本地单测与远端部署
cd subtitle && python3 -m unittest test_subtitle.py
# 在 Atlas 宿主机安装离线模型并重启 systemd 服务
bash /mnt/data/srvor/subtitle/start_subtitle.sh

# 4. 宿主机全栈状态检查与模式切换（仅操作白名单 srvor-* 容器）
bash /mnt/data/srvor/scripts/switch_mode.sh status
# 支持模式: all-resident | video-4p | image-4p | llm-4p | stop
systemctl status frpc srvor-studio srvor-npu5-switchd srvor-subtitle --no-pager
npu-smi info
```

### 6.3 运维安全红线

1. **严禁写入 `/home` 分区**：宿主机 `/home` 已使用 `96%`，所有模型权重、缓存、日志、产物、虚拟环境与备份必须严格落盘 `/mnt/data/srvor/`。
2. **严禁触碰 `NPU 0–3`**：所有新增容器与运维脚本严禁挂载 `/dev/davinci0..3` 或操作现网业务容器。
3. **密钥权限隔离**：`/mnt/data/srvor/webui/.env`、`/mnt/data/srvor/studio/.env`、`/mnt/data/srvor/webui/data/api_keys.json` 及 `switch_token` 必须保持 `0600` 权限，严禁提交明文密钥或 FRP Token 至代码仓库。
