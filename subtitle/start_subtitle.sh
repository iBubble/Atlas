#!/usr/bin/env bash
set -euo pipefail

SUB_DIR="/mnt/data/srvor/subtitle"
VENV_DIR="${SUB_DIR}/venv"
PY_BIN="/root/miniconda3/bin/python3"
PORT="${SUBTITLE_PORT:-29196}"
MODEL_SIZE="${SUBTITLE_WHISPER_MODEL:-small}"
LOCAL_MODEL_DIR="${SUB_DIR}/models/faster-whisper-${MODEL_SIZE}"
MS_BASE="https://modelscope.cn/models/pengzhendong/faster-whisper-${MODEL_SIZE}/resolve/master"

mkdir -p "${SUB_DIR}/models" "${SUB_DIR}/cache" "${SUB_DIR}/tmp" "${SUB_DIR}/pip-cache" "${LOCAL_MODEL_DIR}"
rm -rf "${SUB_DIR}/models/models--Systran--faster-whisper-${MODEL_SIZE}" "${SUB_DIR}/models/.locks/models--Systran--faster-whisper-${MODEL_SIZE}" || true

export TMPDIR="${SUB_DIR}/tmp"
export PIP_CACHE_DIR="${SUB_DIR}/pip-cache"

if [[ ! -x "${VENV_DIR}/bin/python3" ]]; then
  echo "[INFO] Creating Python venv at ${VENV_DIR}..."
  "${PY_BIN}" -m venv "${VENV_DIR}"
fi

echo "[INFO] Installing dependencies into ${VENV_DIR}..."
"${VENV_DIR}/bin/pip" install --upgrade pip -i https://pypi.tuna.tsinghua.edu.cn/simple
"${VENV_DIR}/bin/pip" install -r "${SUB_DIR}/requirements.txt" -i https://pypi.tuna.tsinghua.edu.cn/simple

echo "[INFO] Downloading faster-whisper-${MODEL_SIZE} from ModelScope to ${LOCAL_MODEL_DIR}..."
for fname in config.json tokenizer.json vocabulary.txt model.bin; do
  target="${LOCAL_MODEL_DIR}/${fname}"
  if [[ "${fname}" == "model.bin" ]]; then
    if [[ -f "${target}" && $(wc -c < "${target}") -eq 483546902 ]]; then
      echo "[SKIP] ${fname} already complete (483546902 bytes)."
      continue
    fi
  elif [[ -s "${target}" ]]; then
    echo "[SKIP] ${fname} already present."
    continue
  fi
  echo "[DL] ${MS_BASE}/${fname}"
  curl -fSL --retry 3 --connect-timeout 15 -C - "${MS_BASE}/${fname}" -o "${target}"
done

MODEL_BIN_SIZE=$(wc -c < "${LOCAL_MODEL_DIR}/model.bin")
if [[ "${MODEL_BIN_SIZE}" -lt 400000000 ]]; then
  echo "[ERROR] model.bin size ${MODEL_BIN_SIZE} is unexpectedly small" >&2
  exit 1
fi
echo "[OK] model.bin verified (${MODEL_BIN_SIZE} bytes)."

echo "[INFO] Verifying offline WhisperModel load..."
"${VENV_DIR}/bin/python3" - <<PY
from faster_whisper import WhisperModel
WhisperModel("${LOCAL_MODEL_DIR}", device="cpu", compute_type="int8", cpu_threads=8, local_files_only=True)
print("[OK] Offline WhisperModel loaded cleanly.")
PY

WM_DIR="${SUB_DIR}/models/whitemodel"
mkdir -p "${WM_DIR}"
declare -A WM_MODELS=(
  ["depth_anything_v2_small_q8.onnx"]="https://hf-mirror.com/onnx-community/depth-anything-v2-small/resolve/main/onnx/model_quantized.onnx"
  ["rmbg_1_4_q8.onnx"]="https://hf-mirror.com/briaai/RMBG-1.4/resolve/main/onnx/model_quantized.onnx"
)
for wm_file in "${!WM_MODELS[@]}"; do
  wm_target="${WM_DIR}/${wm_file}"
  if [[ -s "${wm_target}" && $(wc -c < "${wm_target}") -gt 10000000 ]]; then
    echo "[SKIP] ${wm_file} already present."
  else
    echo "[DL] ${WM_MODELS[${wm_file}]}"
    curl -fSL --retry 3 --connect-timeout 15 -C - "${WM_MODELS[${wm_file}]}" -o "${wm_target}"
  fi
done
"${VENV_DIR}/bin/python3" - <<PY
import sys
sys.path.insert(0, "${SUB_DIR}")
from whitemodel import WhiteModelEngine
eng = WhiteModelEngine(model_dir="${WM_DIR}")
assert eng.ready, "whitemodel files missing"
eng.ensure_loaded(need_rmbg=True)
print("[OK] WhiteModel ONNX models loaded cleanly.")
PY

LS_DIR="${SUB_DIR}/models/lipsync"
mkdir -p "${LS_DIR}"
declare -A LS_MIN_BYTES=(
  ["scrfd_2.5g.onnx"]=1000000
  ["wav2lip_gan_96.onnx"]=50000000
  ["gfpgan_1.4.onnx"]=100000000
)
for ls_file in "${!LS_MIN_BYTES[@]}"; do
  ls_target="${LS_DIR}/${ls_file}"
  min_b="${LS_MIN_BYTES[${ls_file}]}"
  if [[ -s "${ls_target}" && $(wc -c < "${ls_target}") -gt "${min_b}" ]]; then
    echo "[SKIP] ${ls_file} already present."
  else
    ls_url="https://hf-mirror.com/facefusion/models-3.0.0/resolve/main/${ls_file}"
    echo "[DL] ${ls_url}"
    curl -fSL --retry 3 --connect-timeout 15 -C - "${ls_url}" -o "${ls_target}.part"
    mv "${ls_target}.part" "${ls_target}"
  fi
done
"${VENV_DIR}/bin/python3" - <<PY
import sys
sys.path.insert(0, "${SUB_DIR}")
from lipsync import LipSyncEngine
eng = LipSyncEngine(model_dir="${LS_DIR}")
assert eng.ready, "lipsync onnx files missing"
print("[OK] LipSync ONNX models verified.")
PY

cp -f "${SUB_DIR}/srvor-subtitle.service" /etc/systemd/system/srvor-subtitle.service
chcon -t bin_t "${SUB_DIR}/venv/bin/"* 2>/dev/null || true
systemctl daemon-reload
systemctl enable srvor-subtitle.service
systemctl restart srvor-subtitle.service

for i in $(seq 1 30); do
  if resp=$(curl -sf --max-time 2 "http://127.0.0.1:${PORT}/healthz" 2>/dev/null); then
    if echo "${resp}" | grep -q '"loaded":true'; then
      echo "[OK] srvor-subtitle is healthy & loaded: ${resp}"
      exit 0
    fi
  fi
  sleep 1
done

echo "[ERROR] srvor-subtitle failed health/loaded check on port ${PORT}" >&2
journalctl -u srvor-subtitle -n 40 --no-pager >&2 || true
exit 1
