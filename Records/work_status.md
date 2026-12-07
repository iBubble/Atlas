# 工作状态存档 (Work Status)

## 📅 2026-12-07 14:18 (CST)
- **✅ Done**:
  - 升级 [lipsync.py](file:///Users/gemini/Projects/Own/KUNGONG/subtitle/lipsync.py) 正脸门控、旋转校平与口周蒙版算法（19/19 单测通过，热重启 `srvor-subtitle`），锁定原片 11 镜时间轴并制备双主角高清参考图
  - 远端防液化渲染（`PID 797356`）已完成 `S03`（`14.38s`）与 `S04`（`15.08s`）落盘，当前正在渲染 `S06`；同时通过 Demucs 预分离缓存 `142.224s` 纯人声 `compose_work/vocals.wav`（`4.4M`）并实测 `LipSyncEngine`/`ASREngine` 就绪
  - 已加固 [compose_antiliquify_mtv.py](file:///Users/gemini/.gemini/antigravity/brain/91097eab-3378-4275-8927-368b2b698163/scratch/compose_antiliquify_mtv.py)、[audit_antiliquify.py](file:///Users/gemini/.gemini/antigravity/brain/91097eab-3378-4275-8927-368b2b698163/scratch/audit_antiliquify.py) 与 [auto_finish_antiliquify.sh](file:///Users/gemini/.gemini/antigravity/brain/91097eab-3378-4275-8927-368b2b698163/scratch/auto_finish_antiliquify.sh)，并在 `kungong-srv` 以独立会话（`PID 2771353`, `PPID 1`）常驻守护，日志 `/mnt/data/srvor/projects/mtv_8b2a8504_antiliquify/logs/auto_finish.log`
- **⏳ To-Do**:
  - 等待远端 7 镜渲染完成后由 `auto_finish_antiliquify.sh` 自动执行对口型合成、原子入库画廊（前缀 `[防液化+近景口型优化]`，保留原片 `/mnt/data/srvor/outputs/videos/mtv_ref2va_20261207_122949_8b2a8504.mp4`）并生成 3 张验收拼图
  - 下次开盖唤醒后拉回 `/mnt/data/srvor/projects/mtv_8b2a8504_antiliquify/logs/` 下的 `new_clips_raw_check.jpg`、`final_antiliquify_audit.jpg`、`closeup_mouth_check.jpg` 目视终检，并将新成片同步备份至本机 `/Users/gemini/Projects/Own/KUNGONG/output/`

## 📅 2026-12-07 16:26 (CST)
- **✅ Done**:
  - 远端无人值守完成 7 镜防液化重渲（`S03/S04/S06/S08/S09/S10/S11`）及新版正脸门控对口型合成（累计 `333` 帧、`142.167s`、`1344×768@24fps`、`aac 48kHz`），以原子方式作为新成品入库 `/mnt/data/srvor/outputs/videos/mtv_ref2va_20261207_161128_antiliquify.mp4`（`[防液化+近景口型优化]` 前缀，完整保留原片）
  - 取消 15 分钟定时巡检 `task-1357`，拉回三张验收拼图并目视终检确认：`S03/S06/S08/S10` 防液化及近景口型自然清晰、老镜无双层字幕重影，同时如实识别 `S09` 原生眼镜重影斜影与 `boy_ref` 室内场景偶发牵引
  - 通过 `rsync` 将新版成片 `.mp4`（`73051479` B，SHA-256 `c13a867e0f92e6ffe2e55abbe664e518a1d54bd97e61ba671b3d311a64c4106b` 一致）及 `.mp4.json` 同步归档至本机 [mtv_ref2va_20261207_161128_antiliquify.mp4](file:///Users/gemini/Projects/Own/KUNGONG/output/mtv_ref2va_20261207_161128_antiliquify.mp4)
- **⏳ To-Do**:
  - 请在作品画廊中试看新版 `[防液化+近景口型优化]` 成片；若需进一步消减 `S09` 原生双框眼镜阴影，可单独对该单镜重抽干净纯色/柔光男主关键帧后再局部替换


## 📅 2026-12-07 17:01 (CST)
- **✅ Done**:
  - 根治 YuE2-3B API `180s socket hang up` 与僵尸锁死：改造 [engine.py](file:///Users/gemini/Projects/Own/KUNGONG/music/engine.py)、[task_manager.py](file:///Users/gemini/Projects/Own/KUNGONG/music/task_manager.py) 与 [server.py](file:///Users/gemini/Projects/Own/KUNGONG/music/server.py)，实现断连秒级中止放锁、开放异步音乐任务 `/v1/music/tasks` 与 `/v1/music/{status,queue}`，并在不中断同容器 `MiniMax-H3` 的前提下无损重启 `srvor-yue2`（`9/9` pytest 通过 + 线上真实断连中止与 `waiting_npu` 避让实测通过）
  - 落地方案 C NPU 6–7 视频/音乐跨链路互斥调度：新增 [video_npu7_mutex.go](file:///Users/gemini/Projects/Own/KUNGONG/webui/internal/gateway/video_npu7_mutex.go) 实现外部视频零感知延迟队列与音乐避让，合并 WebUI `npu67` 串行组并升级 `proxy`/`tasks`/`telemetry`/`catalog`/`api-docs.js`（Go `18/18` 包 `-race` 与 `node --check` 全部通过）
  - 新版 `arm64` 二进制已推送至 `/mnt/data/srvor/webui/srvor-webui.next`（SHA-256 `99c957...`），并启动 `apply_pending_update.py`（PID `1320872`）等待当前 3 个排队/运行中的视频与 MTV 任务清空后自动原子热切
- **⏳ To-Do**:
  - 待 `apply_pending_update.py` 完成 `srvor-webui.next` 自动原子热切后，确认 `/api/endpoints`、`/api/telemetry` 与 `/v1/video/videos` 延迟队列在线生效
  - 向第三方同步新接口使用规范（推荐异步三步流 `POST /v1/music/tasks` + 探活 `/v1/music/status` + 短烟测限长参数）
