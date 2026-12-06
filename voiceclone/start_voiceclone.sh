#!/usr/bin/env bash
set -euo pipefail

APP_DIR="/mnt/data/srvor/voiceclone"
VENV_PY="/mnt/data/srvor/venvs/voiceclone/bin/python3"
PORT="${VOICECLONE_PORT:-29110}"
HOST="${VOICECLONE_HOST:-127.0.0.1}"

export HF_ENDPOINT="https://hf-mirror.com"
export HF_HUB_CACHE="/mnt/data/srvor/weights/voiceclone/hf"
export TORCH_HOME="/mnt/data/srvor/weights/voiceclone/torch"
export VOICECLONE_SEEDVC_DIR="${APP_DIR}/seed-vc"
export VOICECLONE_CKPT_DIR="/mnt/data/srvor/weights/voiceclone"
export VOICECLONE_VOICES_DIR="/mnt/data/srvor/outputs/voices"

mkdir -p "${HF_HUB_CACHE}" "${TORCH_HOME}" "${VOICECLONE_VOICES_DIR}" /mnt/data/srvor/logs
cd "${APP_DIR}"
exec "${VENV_PY}" -m uvicorn server:app --host "${HOST}" --port "${PORT}" --workers 1
