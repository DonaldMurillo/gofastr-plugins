#!/usr/bin/env sh
# Fetch a quantized Whisper ONNX model from HuggingFace into a directory usable
# with speech.WithModels(os.DirFS(baseDir)).
#
# Usage:
#   ./speech/scripts/fetch-model.sh [models-root-dir] [model-name]
#
# Defaults to ./speech-models and whisper-tiny.en (Xenova/whisper-tiny.en).

set -eu

MODELS_DIR="${1:-./speech-models}"
MODEL="${2:-whisper-tiny.en}"
HF_REPO="Xenova/${MODEL}"
BASE_URL="https://huggingface.co/${HF_REPO}/resolve/main"
DEST="${MODELS_DIR}/${MODEL}"

mkdir -p "${DEST}/onnx"

for f in \
  added_tokens.json \
  config.json \
  generation_config.json \
  merges.txt \
  normalizer.json \
  preprocessor_config.json \
  special_tokens_map.json \
  tokenizer.json \
  tokenizer_config.json \
  vocab.json \
  onnx/encoder_model_quantized.onnx \
  onnx/decoder_model_merged_quantized.onnx
do
  echo "Downloading ${HF_REPO}/${f}..."
  curl -fsSL "${BASE_URL}/${f}" -o "${DEST}/${f}"
done

echo "Model written to ${DEST}:"
ls -lh "${DEST}" "${DEST}/onnx"
