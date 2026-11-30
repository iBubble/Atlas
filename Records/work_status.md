# 工作状态存档 (Work Status)

## 📅 2026-11-30 00:31 (CST)
- **✅ Done**:
  - **根治 `MiniMax-H3` 视频生成液化与重影缺陷**：定位远端补丁 `enable_cache_for_minimax_h3` 漏刷 `transformers_ref`（导致 `ref2va` 跨请求跳步 70%）及默认 `RAINFUSION_ATTN (sparsity=0.80, start_step=0)` / `Cache-DiT (Fn=1, R=0.24, MC=3)` 过激进问题；修复 `/mnt/data/srvor/patches/Minimax-H3-Optimization/vllm-omni-h3-optimization-full-v0.28.0.patch` 双 `DiT` 刷新并备份至 `/mnt/data/srvor/backups/h3_video_planA_20261129_231737/`
  - **落地防液化平衡版服务端配置并重建 `srvor-h3-video`**：更新 `/mnt/data/srvor/scripts/start_h3_video.sh` 与 `/mnt/data/srvor/compose/docker-compose.yml` 为 `RAINFUSION_ATTN (sparsity=0.55, start_step=5, end_step=2)` + 保守 `Cache-DiT (Fn=2, Bn=1, max_warmup_steps=6, residual_diff_threshold=0.10, max_continuous_cached_steps=1)`；`switch_mode.sh status` 与 `NPU 0–7` 核验全栈正常
  - **完成端到端生成与抽帧肉眼验收**：实测 `t2va`（`4.0s, 1344×768, 21步 res_multistep`）`199.6s` 成功（`HTTP 200`），日志确认双 `DiT` 同步刷新且前 5 / 后 2 步走全稠密，抽帧人物面部与古装动作清晰无液化，并同步更新 [README.md](file:///Users/gemini/Projects/Own/KUNGONG/README.md)
- **⏳ To-Do**:
  - 若第三方应用继续高频提交 `ref2va` 8 秒 + 5 张参考图（130k tokens）重型任务，需提示调用方将轮询超时放宽至 ≥25 分钟、或减少参考图至 1–3 张 / 改用 `ref2v_8step` Turbo LoRA
  - 其余全栈服务在线运行无未决阻塞项


## 📅 2026-11-30 00:27 (CST)
- **✅ Done**:
  - **正式上线增量改造版 `srvor-studio`**：本地 `go vet ./...`、`go test -count=1 ./...`（8 包）与 5 个 JS `node --check` 全绿；备份远端旧包至 `srvor-studio.bak.20261129_232702` 并部署新版至 `127.0.0.1:29107`，公网 `http://47.103.55.200:29105/healthz` 及 `/step-images.js`、`/step-editor.js`、`/editor.css`、`/app.js` 生效
  - **跑通《竹韵黔心》16 页 PDF 全节点全链路连续成片（项目保留于线上）**：`proj_1795966067365_b56a1349e3` 完成 16 页解析 (`37.16s`) -> 5 节点分析 (`1m43s`) -> 5 张默认 `z_image` 生图 (`3~15s`) -> 5 段 `fl2v_4step` 纯净无声视频（进度严格单调无回跳，`ffprobe` 均仅 1 条视频流） -> 同步 5 片段（`volume:0`）+ 11 条三类字幕 + `guofeng_bamboo` 自动配乐 + `crossfade (0.5s)` 导出（`17s`）
  - **完成成片多维核验与本地存档**：保存至 [竹韵黔心_全链路连续成片.mp4](file:///Users/gemini/Projects/Own/KUNGONG/output/竹韵黔心_全链路连续成片.mp4)（`1280×720@24fps`, `24.375s`, `36,660,349 B`, H.264 + AAC 48kHz 立体声，`mean=-27.7dB`/`max=-15.1dB`）；片头/中段/后段 3 帧清晰无重叠乱码；`frpc` `29102` 转发原样恢复且 NPU 0–7 健康无损
- **⏳ To-Do**:
  - 在浏览器访问 `http://47.103.55.200:29105`（账号 `admin` / `admin1q2w3e`）查看已保留的演示项目 `竹韵黔心-全链路连续成片演示` 与成片播放效果
  - 其余现网服务与工坊均在线运行无未决阻塞项


## 📅 2026-11-30 00:59 (CST)
- **✅ Done**:
  - **正式上线 9 种 FFmpeg 4.2.4 兼容转场与剪辑台升级**：`go vet ./...`、`go test -count=1 ./...`（8 包）与 5 个 JS `node --check` 全通过；备份旧版至 `srvor-studio.bak.20261130_005706`，发布新版至 `127.0.0.1:29107`，公网 `/healthz` 及 `/step-editor.js`、`/editor.css` 生效
  - **实测远端 FFmpeg 4.2.4 多种新转场连续导出与本地存档**：基于保留项目 `proj_1795966067365_b56a1349e3` 配置 `fade_white`、`blur_fade`、`slide_left`、`slide_up`（`0.6s`，末段 `none`）一次导出成功（耗时 `20s`），成片落盘 [竹韵黔心_多转场连续成片.mp4](file:///Users/gemini/Projects/Own/KUNGONG/output/竹韵黔心_多转场连续成片.mp4)
  - **完成成片多维与 4 处转场抽帧核验**：`ffprobe` 验证 `1280×720@24fps`、`duration=24.057s`、`35,837,581 B`、H.264 + AAC 48kHz 立体声（`mean=-27.7dB`/`max=-15.1dB`）；`t=5.12s`/`10.03s`/`14.60s`/`19.17s` 4 帧实测闪白、模糊叠化、左滑与上推过渡清晰无错位，NPU 0–7 健康无损
- **⏳ To-Do**:
  - 浏览器打开 `http://47.103.55.200:29105`（`admin` / `admin1q2w3e`）进入 `竹韵黔心-全链路连续成片演示` Step 4 体验 9 种转场实时预览与一键批量应用
  - 其余现网服务与工坊均在线运行无未决阻塞项
