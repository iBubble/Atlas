#!/usr/bin/env bash
# srvor-studio 纯 CPU 服务部署与启动脚本（在目标主机 kungong-srv 上执行）
set -euo pipefail

STUDIO_DIR="/mnt/data/srvor/studio"
BIN_PATH="${STUDIO_DIR}/srvor-studio"
ENV_FILE="${STUDIO_DIR}/.env"
SERVICE_SRC="${STUDIO_DIR}/srvor-studio.service"
SERVICE_DST="/etc/systemd/system/srvor-studio.service"

echo "[1/5] 初始化运行目录..."
mkdir -p "${STUDIO_DIR}/data" "${STUDIO_DIR}/logs"

if [[ ! -x "${BIN_PATH}" ]]; then
  echo "错误: 未找到可执行文件 ${BIN_PATH}" >&2
  exit 1
fi
chcon -t bin_t "${BIN_PATH}" 2>/dev/null || true

echo "[2/5] 检查并生成 .env 运行配置..."
if [[ ! -f "${ENV_FILE}" ]]; then
  SESSION_SECRET="$(openssl rand -hex 32)"
  cat > "${ENV_FILE}" <<EOF
STUDIO_LISTEN_ADDR=127.0.0.1:29107
STUDIO_USERNAME=admin
STUDIO_PASSWORD=admin1q2w3e
STUDIO_SESSION_SECRET=${SESSION_SECRET}
STUDIO_COOKIE_SECURE=false
STUDIO_DATA_DIR=/mnt/data/srvor/studio/data
STUDIO_LOGS_DIR=/mnt/data/srvor/logs
STUDIO_PDFTOPPM_BIN=/usr/bin/pdftoppm
STUDIO_PDFTOTEXT_BIN=/usr/bin/pdftotext
STUDIO_FFMPEG_BIN=/usr/bin/ffmpeg
STUDIO_FFPROBE_BIN=/usr/bin/ffprobe
STUDIO_FONT_DIR=/usr/share/fonts/google-noto-cjk
SRVOR_LLM_URL=http://127.0.0.1:29101
SRVOR_Z_IMAGE_URL=http://127.0.0.1:29103
SRVOR_QWEN_EDIT_URL=http://127.0.0.1:29105
SRVOR_VIDEO_URL=http://127.0.0.1:29102
SRVOR_TURBO_FL2V_PATH=/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors
EOF
  chmod 600 "${ENV_FILE}"
  echo "已生成 ${ENV_FILE}（含随机 STUDIO_SESSION_SECRET）"
else
  echo "已存在 ${ENV_FILE}，保留现有配置"
fi

echo "[3/5] 安装 systemd 服务单元..."
if [[ -f "${SERVICE_SRC}" ]]; then
  cp "${SERVICE_SRC}" "${SERVICE_DST}"
fi
systemctl daemon-reload
systemctl enable --now srvor-studio

echo "[4/5] 等待健康检查..."
for _ in $(seq 1 15); do
  if curl -fsS "http://127.0.0.1:29107/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

echo "[5/5] 输出服务与端口核验信息..."
systemctl status srvor-studio --no-pager | head -25
ss -tlnp | grep 29107 || true
curl -fsS "http://127.0.0.1:29107/healthz"
echo ""
