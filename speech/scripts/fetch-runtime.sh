#!/usr/bin/env sh
# Fetch the pinned Transformers.js + ONNX Runtime Web assets required by the
# GoFastr speech plugin (served same-origin via speech.WithRuntime(os.DirFS(dir))).
#
# Usage:
#   ./speech/scripts/fetch-runtime.sh [output-dir]
#
# Defaults to ./speech-runtime. Requires curl and tar (or npm).

set -eu

OUT_DIR="${1:-./speech-runtime}"
TF_VERSION="4.3.2"
ORT_VERSION="1.31.0-dev.20260914-8d8527a0"

mkdir -p "$OUT_DIR"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Fetching @huggingface/transformers@${TF_VERSION}..."
curl -fsSL "https://registry.npmjs.org/@huggingface/transformers/-/transformers-${TF_VERSION}.tgz" \
  -o "${TMP_DIR}/tf.tgz"
tar -xzf "${TMP_DIR}/tf.tgz" -C "$TMP_DIR" package/dist/transformers.web.min.js
# Rewrite the bare ESM specifiers so browsers resolve onnxruntime-web same-origin
# from the compute asset directory without a bundler or import map.
sed -e 's|"onnxruntime-web/webgpu"|"./ort.webgpu.bundle.min.mjs"|g' \
    -e 's|"onnxruntime-common"|"./ort.webgpu.bundle.min.mjs"|g' \
  "${TMP_DIR}/package/dist/transformers.web.min.js" > "${OUT_DIR}/transformers.web.min.js"
rm -rf "${TMP_DIR}/package"

echo "Fetching onnxruntime-web@${ORT_VERSION}..."
curl -fsSL "https://registry.npmjs.org/onnxruntime-web/-/onnxruntime-web-${ORT_VERSION}.tgz" \
  -o "${TMP_DIR}/ort.tgz"
tar -xzf "${TMP_DIR}/ort.tgz" -C "$TMP_DIR" \
  package/dist/ort.webgpu.bundle.min.mjs \
  package/dist/ort-wasm-simd-threaded.mjs \
  package/dist/ort-wasm-simd-threaded.wasm
cp "${TMP_DIR}/package/dist/ort.webgpu.bundle.min.mjs" "${OUT_DIR}/ort.webgpu.bundle.min.mjs"
cp "${TMP_DIR}/package/dist/ort-wasm-simd-threaded.mjs" "${OUT_DIR}/ort-wasm-simd-threaded.mjs"
cp "${TMP_DIR}/package/dist/ort-wasm-simd-threaded.wasm" "${OUT_DIR}/ort-wasm-simd-threaded.wasm"

echo "Whisper runtime written to ${OUT_DIR}:"
ls -lh "$OUT_DIR"
