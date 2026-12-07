#!/usr/bin/env bash
set -euo pipefail

CONTAINER_NAME="${YUE2_CONTAINER_NAME:-srvor-h3-video}"
VENV_DIR="/mnt/data/srvor/venvs/yue2"
MUSIC_DIR="/mnt/data/srvor/music"
YUE2_DIR="/mnt/data/srvor/weights/YuE2-3B"
VAE_DIR="/mnt/data/srvor/weights/YuE2-Vae"
SHEETSAGE_DIR="/mnt/data/srvor/weights/SheetSage2"
CACHE_DIR="/mnt/data/srvor/cache/yue2"
HOST_LOG_DIR="/mnt/data/srvor/logs"
PORT="${YUE2_PORT:-29109}"
HOST="${YUE2_HOST:-0.0.0.0}"

if ! docker ps --format "{{.Names}}" | grep -qx "${CONTAINER_NAME}"; then
  echo "[ERROR] Host container ${CONTAINER_NAME} is not running. Start MiniMax-H3 first." >&2
  exit 1
fi

for req_path in \
  "${VENV_DIR}/bin/python3" \
  "${MUSIC_DIR}/server.py" \
  "${YUE2_DIR}/model.safetensors" \
  "${VAE_DIR}/model.safetensors" \
  "${SHEETSAGE_DIR}/model.safetensors"; do
  if ! docker exec "${CONTAINER_NAME}" test -f "${req_path}" 2>/dev/null; then
    echo "[ERROR] ${CONTAINER_NAME} missing ${req_path}. Check mounts and weights first." >&2
    exit 1
  fi
done

mkdir -p "${HOST_LOG_DIR}" "${CACHE_DIR}" "${CACHE_DIR}/tasks"

# Gracefully stop any previously running co-resident YuE2 process inside srvor-h3-video.
docker exec "${CONTAINER_NAME}" bash -lc "
  for p in \$(ps -eo pid,args | awk '/\/mnt\/data\/srvor\/music\/server\.py/ && !/awk/ {print \$1}'); do
    kill -TERM \$p 2>/dev/null || true
  done
  sleep 1
" || true

# Note: srvor-h3-video maps /dev/davinci6 -> local 0, /dev/davinci7 -> local 1.
# Locking ASCEND_RT_VISIBLE_DEVICES=1 pins YuE2-3B + YuE2-Vae + SheetSage2 strictly to physical NPU 7.
echo "[INFO] Starting YuE2-3B + SheetSage2 co-resident inside ${CONTAINER_NAME} (physical NPU 7, port=${PORT})..."
docker exec -d \
  -e ASCEND_RT_VISIBLE_DEVICES=1 \
  -e PYTORCH_NPU_ALLOC_CONF=expandable_segments:True \
  -e LD_PRELOAD=/usr/lib/aarch64-linux-gnu/libjemalloc.so.2 \
  -e TASK_QUEUE_ENABLE=1 \
  -e OMP_NUM_THREADS=4 \
  -e OMP_PROC_BIND=false \
  -e TZ=Asia/Shanghai \
  -e HF_HOME=/root/.cache/yue2/hf \
  -e TORCH_HOME=/root/.cache/yue2/torch \
  -e XDG_CACHE_HOME=/root/.cache/yue2/xdg \
  -e YUE2_MODEL_DIR="${YUE2_DIR}" \
  -e YUE2_VAE_DIR="${VAE_DIR}" \
  -e SHEETSAGE2_MODEL_DIR="${SHEETSAGE_DIR}" \
  -e MERT2_MODEL_DIR="/root/.cache/yue2/MERT-v2-FullSong" \
  -e YUE2_LOG_PATH=/logs/yue2.log \
  -e YUE2_VIDEO_URL="http://127.0.0.1:29102" \
  -e YUE2_ASYNC_TASK_DIR="${CACHE_DIR}/tasks" \
  -e YUE2_HOST="${HOST}" \
  -e YUE2_PORT="${PORT}" \
  -e YUE2_PRELOAD=1 \
  "${CONTAINER_NAME}" bash -lc "
set -euo pipefail
source /usr/local/Ascend/ascend-toolkit/set_env.sh || true
mkdir -p /root/.cache/yue2/{hf,torch,xdg}
echo \"=== [START] \$(date -Iseconds) srvor-yue2 (co-resident in ${CONTAINER_NAME}, NPU 7) port=${PORT} ===\" >> /logs/yue2.log
cd \"${MUSIC_DIR}\"
exec \"${VENV_DIR}/bin/python3\" \"${MUSIC_DIR}/server.py\" >> /logs/yue2.log 2>&1
"
echo "[OK] Co-resident YuE2-3B + SheetSage2 launched inside ${CONTAINER_NAME} on port ${PORT} (logs: /logs/yue2.log)."
