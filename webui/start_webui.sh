#!/usr/bin/env bash
set -euo pipefail

WEBUI_DIR="/mnt/data/srvor/webui"
OUTPUTS_DIR="/mnt/data/srvor/outputs"
LOGS_DIR="/mnt/data/srvor/logs"
DATA_DIR="${WEBUI_DIR}/data"
ENV_FILE="${WEBUI_DIR}/.env"
IMAGE_NAME="srvor-webui:latest"
CONTAINER_NAME="srvor-webui"
PORT="${WEBUI_PORT:-29104}"

mkdir -p "${WEBUI_DIR}" "${OUTPUTS_DIR}/images" "${OUTPUTS_DIR}/videos"
chown root:orsys "${WEBUI_DIR}" "${OUTPUTS_DIR}" "${OUTPUTS_DIR}/images" "${OUTPUTS_DIR}/videos"
chmod 750 "${WEBUI_DIR}" "${OUTPUTS_DIR}" "${OUTPUTS_DIR}/images" "${OUTPUTS_DIR}/videos"
mkdir -p "${DATA_DIR}"
chown root:root "${DATA_DIR}"
chmod 700 "${DATA_DIR}"

if [[ ! -f "${WEBUI_DIR}/srvor-webui" || ! -f "${WEBUI_DIR}/Dockerfile" ]]; then
  echo "[ERROR] Missing ${WEBUI_DIR}/srvor-webui binary or Dockerfile" >&2
  exit 1
fi

if [[ ! -f "${ENV_FILE}" ]]; then
  ACCESS_KEY="$(openssl rand -hex 24 2>/dev/null || head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  SESSION_SECRET="$(openssl rand -hex 32 2>/dev/null || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  cat > "${ENV_FILE}" <<EOF
WEBUI_LISTEN_ADDR=0.0.0.0:${PORT}
WEBUI_ACCESS_KEY=${ACCESS_KEY}
WEBUI_SESSION_SECRET=${SESSION_SECRET}
WEBUI_COOKIE_SECURE=false
WEBUI_OUTPUTS_DIR=/app/outputs
SRVOR_LLM_URL=http://127.0.0.1:29101
SRVOR_Z_IMAGE_URL=http://127.0.0.1:29103
SRVOR_QWEN_EDIT_URL=http://127.0.0.1:29105
SRVOR_IMAGE_URL=http://127.0.0.1:29106
SRVOR_VIDEO_URL=http://127.0.0.1:29102
SRVOR_SUBTITLE_URL=http://127.0.0.1:29196
SRVOR_SWITCHD_URL=http://127.0.0.1:29195
SRVOR_TURBO_FL2V_PATH=/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_fl2v_turbo_4step_v1.0_768p_bf16.safetensors
SRVOR_TURBO_REF2V_PATH=/mnt/data/srvor/weights/Minimax-h3-Turbo/minimax_h3_ref2v_turbo_8step_v1.0_768p_bf16.safetensors
SRVOR_LORAS_DIR=/mnt/data/srvor/weights/loras
EOF
  chown root:root "${ENV_FILE}"
  chmod 600 "${ENV_FILE}"
  echo "[INFO] Generated initial access key at ${ENV_FILE} (mode 600)"
else
  chmod 600 "${ENV_FILE}"
fi

echo "[INFO] Building offline Docker image ${IMAGE_NAME}..."
docker build -t "${IMAGE_NAME}" "${WEBUI_DIR}"

if docker ps -a --format '{{.Names}}' | grep -qx "${CONTAINER_NAME}"; then
  docker rm -f "${CONTAINER_NAME}" >/dev/null
fi

echo "[INFO] Starting isolated container ${CONTAINER_NAME} on 0.0.0.0:${PORT} (0 NPU devices)..."
docker run -d \
  --name "${CONTAINER_NAME}" \
  --restart unless-stopped \
  --security-opt label=disable \
  --network host \
  --env-file "${ENV_FILE}" \
  -e TZ=Asia/Shanghai \
  -e "SRVOR_Z_IMAGE_URL=${SRVOR_Z_IMAGE_URL:-http://127.0.0.1:29103}" \
  -e "SRVOR_QWEN_EDIT_URL=${SRVOR_QWEN_EDIT_URL:-http://127.0.0.1:29105}" \
  -e "SRVOR_IMAGE_URL=${SRVOR_IMAGE_URL:-http://127.0.0.1:29106}" \
  -e "SRVOR_VOICECLONE_URL=${SRVOR_VOICECLONE_URL:-http://127.0.0.1:29110}" \
  -e "SRVOR_SUBTITLE_URL=${SRVOR_SUBTITLE_URL:-http://127.0.0.1:29196}" \
  -e "SRVOR_SWITCHD_URL=${SRVOR_SWITCHD_URL:-http://127.0.0.1:29195}" \
  -e "SRVOR_LORAS_DIR=${SRVOR_LORAS_DIR:-/mnt/data/srvor/weights/loras}" \
  -v "${OUTPUTS_DIR}:/app/outputs" \
  -v "/usr/share/fonts/custom-art:/app/art-fonts:ro" \
  -v "${DATA_DIR}:/app/data" \
  -v "${LOGS_DIR}:/app/logs:ro" \
  -v "/mnt/data/srvor/weights/loras:/mnt/data/srvor/weights/loras:ro" \
  -v "/mnt/data/srvor/weights/Minimax-h3-Turbo:/mnt/data/srvor/weights/Minimax-h3-Turbo:ro" \
  "${IMAGE_NAME}" >/dev/null

for i in $(seq 1 15); do
  if curl -sf --max-time 2 "http://127.0.0.1:${PORT}/healthz" >/dev/null 2>&1; then
    echo "[OK] ${CONTAINER_NAME} is healthy on http://127.0.0.1:${PORT}"
    exit 0
  fi
  sleep 0.5
done

echo "[ERROR] ${CONTAINER_NAME} failed health check on port ${PORT}" >&2
docker logs --tail 50 "${CONTAINER_NAME}" >&2 || true
exit 1
