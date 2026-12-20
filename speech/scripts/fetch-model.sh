#!/usr/bin/env sh
# Fetch a quantized Whisper ONNX model from HuggingFace into a directory usable
# with speech.WithModels(os.DirFS(baseDir)).
#
# Usage:
#   ./speech/scripts/fetch-model.sh [models-root-dir] [model-name]
#
# Defaults to ./speech-models and whisper-tiny.en (Xenova/whisper-tiny.en pinned
# to commit 79fb389fc764e7c395bd330e9531d9d32ada7049 with SHA-256 verification).
# Set HF_REV to pin a specific commit when fetching another model, and optionally
# set SHA256_MANIFEST=/path/to/checksums.txt ("<sha256>  <relative-path>" lines)
# to verify custom models or revisions.

set -eu

MODELS_DIR="${1:-./speech-models}"
MODEL="${2:-whisper-tiny.en}"
PINNED_TINY_EN_REV="79fb389fc764e7c395bd330e9531d9d32ada7049"

case "$MODEL" in
  ""|"."|".."|*[!A-Za-z0-9._-]*)
    echo "error: invalid model name '${MODEL}' (allowed: [A-Za-z0-9._-]+)" >&2
    exit 1
    ;;
esac

if [ -n "${HF_REV:-}" ]; then
  case "$HF_REV" in
    *".."*|*[!A-Za-z0-9._/-]*)
      echo "error: invalid HF_REV '${HF_REV}'" >&2
      exit 1
      ;;
  esac
  REV="$HF_REV"
elif [ "$MODEL" = "whisper-tiny.en" ]; then
  REV="$PINNED_TINY_EN_REV"
else
  REV="main"
fi

HF_REPO="Xenova/${MODEL}"
BASE_URL="https://huggingface.co/${HF_REPO}/resolve/${REV}"
DEST="${MODELS_DIR}/${MODEL}"

verify_sha256() {
  file="$1"
  expected="$2"
  if command -v sha256sum >/dev/null 2>&1; then
    got="$(sha256sum "$file" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    got="$(shasum -a 256 "$file" | awk '{print $1}')"
  else
    echo "error: sha256sum or shasum is required to verify model integrity" >&2
    exit 1
  fi
  if [ "$got" != "$expected" ]; then
    echo "error: SHA-256 mismatch for ${file}: got ${got}, expected ${expected}" >&2
    exit 1
  fi
}

expected_tiny_en_sha() {
  case "$1" in
    added_tokens.json) echo "598c98875c01fe7ebd08ba6779f052f1136de6d36d9e7b99e04b432f78ecb28d" ;;
    config.json) echo "37a1073be00d19118c06557896c7c148598f4d8277edc0f5bc07c9f5554839f1" ;;
    generation_config.json) echo "132c95ba9db45f4498f2eab3fea7c1d6a174005010f8f6b7d20cfd5e9795996b" ;;
    merges.txt) echo "1ce1664773c50f3e0cc8842619a93edc4624525b728b188a9e0be33b7726adc5" ;;
    normalizer.json) echo "bf1c507dc8724ca9cf9903640dacfb69dae2f00edee4f21ceba106a7392f26dd" ;;
    preprocessor_config.json) echo "a6a76d28c93edb273669eb9e0b0636a2bddbb1272c3261e47b7ca6dfdbac1b8d" ;;
    special_tokens_map.json) echo "7da611d517fe29e77335b8d384e71795fb7b37cbf95bdc3b5252fa7e09dd1f8" ;;
    tokenizer.json) echo "c6ee8f089220a5b1188f6426456772572671c6141ae007eecb83c6a8349f5deb" ;;
    tokenizer_config.json) echo "e082c1ad251541bf277967a703252cddd4bb37a71a43737e03d050c22ec08238" ;;
    vocab.json) echo "f6bd25a65e4e63ca31360e9fb11c7e4f9a391a78385d640acd814092dd6eee4f" ;;
    onnx/encoder_model_quantized.onnx) echo "8cc3c6f8563d1b3fbd2c5af9f64c2bed8b020bc593c402d1ef53b9f08fbf1b90" ;;
    onnx/decoder_model_merged_quantized.onnx) echo "dbb2e063b7fbc41d9803b9698f93ecb035c50cbb3fb87b56cb131e4a5eb99059" ;;
    *) echo "" ;;
  esac
}

lookup_manifest_sha() {
  manifest="$1"
  rel="$2"
  awk -v target="$rel" '$2 == target || $2 == ("*" target) { print $1; exit }' "$manifest"
}

mkdir -p "${DEST}/onnx"
TMP_DIR="$(mktemp -d)"
STAGE_TAG=".gofastr-stage.$$"
cleanup() {
  rm -rf "$TMP_DIR"
  rm -f "${DEST}/."*"${STAGE_TAG}" "${DEST}/onnx/."*"${STAGE_TAG}"
}
trap cleanup EXIT INT TERM
STAGE="${TMP_DIR}/${MODEL}"
mkdir -p "${STAGE}/onnx"

VERIFIED=0
if [ -n "${SHA256_MANIFEST:-}" ]; then
  if [ ! -f "$SHA256_MANIFEST" ]; then
    echo "error: SHA256_MANIFEST not found: ${SHA256_MANIFEST}" >&2
    exit 1
  fi
  VERIFIED=1
elif [ "$MODEL" = "whisper-tiny.en" ] && [ "$REV" = "$PINNED_TINY_EN_REV" ]; then
  VERIFIED=1
fi

FILES="
  added_tokens.json
  config.json
  generation_config.json
  merges.txt
  normalizer.json
  preprocessor_config.json
  special_tokens_map.json
  tokenizer.json
  tokenizer_config.json
  vocab.json
  onnx/encoder_model_quantized.onnx
  onnx/decoder_model_merged_quantized.onnx
"

for f in $FILES; do
  echo "Downloading ${HF_REPO}@${REV}/${f}..."
  curl -fsSL "${BASE_URL}/${f}" -o "${STAGE}/${f}"
  if [ -n "${SHA256_MANIFEST:-}" ]; then
    want="$(lookup_manifest_sha "$SHA256_MANIFEST" "$f")"
    if [ -z "$want" ]; then
      echo "error: ${f} missing from SHA256_MANIFEST (${SHA256_MANIFEST})" >&2
      exit 1
    fi
    verify_sha256 "${STAGE}/${f}" "$want"
  elif [ "$MODEL" = "whisper-tiny.en" ] && [ "$REV" = "$PINNED_TINY_EN_REV" ]; then
    verify_sha256 "${STAGE}/${f}" "$(expected_tiny_en_sha "$f")"
  fi
done

# Stage all verified files onto the destination filesystem with world-readable
# permissions first, then publish each file via an atomic same-filesystem rename
# so downloads and staging never touch live files, no file is truncated in place,
# unrelated files are preserved, and there is no missing-directory window.
for f in $FILES; do
  dir="$(dirname "$f")"
  base="$(basename "$f")"
  if [ "$dir" = "." ]; then
    tmp_dst="${DEST}/.${base}${STAGE_TAG}"
  else
    tmp_dst="${DEST}/${dir}/.${base}${STAGE_TAG}"
  fi
  cp "${STAGE}/${f}" "$tmp_dst"
  chmod 0644 "$tmp_dst"
done

for f in $FILES; do
  dir="$(dirname "$f")"
  base="$(basename "$f")"
  if [ "$dir" = "." ]; then
    mv -f "${DEST}/.${base}${STAGE_TAG}" "${DEST}/${f}"
  else
    mv -f "${DEST}/${dir}/.${base}${STAGE_TAG}" "${DEST}/${f}"
  fi
done

if [ "$VERIFIED" -eq 1 ]; then
  echo "Model verified (SHA-256) and installed to ${DEST}:"
else
  echo "WARNING: Model installed WITHOUT SHA-256 verification to ${DEST} (set SHA256_MANIFEST=<file> to verify custom models/revisions):"
fi
ls -lh "${DEST}" "${DEST}/onnx"
