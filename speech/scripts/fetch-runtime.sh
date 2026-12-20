#!/usr/bin/env sh
# Fetch the pinned Transformers.js + ONNX Runtime Web assets required by the
# GoFastr speech plugin (served same-origin via speech.WithRuntime(os.DirFS(dir))).
#
# Usage:
#   ./speech/scripts/fetch-runtime.sh [output-dir]
#
# Defaults to ./speech-runtime. Requires curl, tar, and sha256sum (or shasum).

set -eu

OUT_DIR="${1:-./speech-runtime}"
OUT_DIR="${OUT_DIR%/}"
case "$OUT_DIR" in
  ""|"."|"/"|"..")
    echo "error: output directory must be a named path (got '${1:-}')" >&2
    exit 1
    ;;
esac
TF_VERSION="4.3.2"
ORT_VERSION="1.31.0-dev.20260914-8d8527a0"

# Pinned SHA-256 checksums of the upstream unmodified assets (verified before
# rewriting bare ESM specifiers so GNU and BSD sed trailing-newline differences
# never break macOS).
SHA_TRANSFORMERS_UPSTREAM="ecaf2c7dce4bcbe882d1ec6e67c2f537720e0e47169e5f7e60f2c019fba91682"
SHA_ORT_BUNDLE="7c93a51e9906b246af505bbfbfa4e5806ebe70a081ab0ca0d34e1180293f4f8d"
SHA_ORT_MJS="c57ca56328877353a575e51bbca6f18450027d6c9bf2307a2cb2c41363b4de9f"
SHA_ORT_WASM="06ba057753da3847e4c24f02d91ab133455b0817c69a44993a9a53a2146df9e3"

verify_sha256() {
  file="$1"
  expected="$2"
  if command -v sha256sum >/dev/null 2>&1; then
    got="$(sha256sum "$file" | awk '{print $1}')"
  elif command -v shasum >/dev/null 2>&1; then
    got="$(shasum -a 256 "$file" | awk '{print $1}')"
  else
    echo "error: sha256sum or shasum is required to verify asset integrity" >&2
    exit 1
  fi
  if [ "$got" != "$expected" ]; then
    echo "error: SHA-256 mismatch for ${file}: got ${got}, expected ${expected}" >&2
    exit 1
  fi
}

PARENT_DIR="$(dirname "$OUT_DIR")"
mkdir -p "$PARENT_DIR"
TMP_DIR="$(mktemp -d)"
STAGE_DIR="$(mktemp -d "${PARENT_DIR}/.speech-runtime.stage.XXXXXX")"
cleanup() {
  rm -rf "$TMP_DIR"
  if [ -n "${STAGE_DIR:-}" ] && [ -e "$STAGE_DIR" ]; then
    rm -rf "$STAGE_DIR"
  fi
}
trap cleanup EXIT INT TERM

echo "Fetching @huggingface/transformers@${TF_VERSION}..."
curl -fsSL "https://registry.npmjs.org/@huggingface/transformers/-/transformers-${TF_VERSION}.tgz" \
  -o "${TMP_DIR}/tf.tgz"
tar -xzf "${TMP_DIR}/tf.tgz" -C "$TMP_DIR" package/dist/transformers.web.min.js
verify_sha256 "${TMP_DIR}/package/dist/transformers.web.min.js" "$SHA_TRANSFORMERS_UPSTREAM"
# Rewrite the bare ESM specifiers so browsers resolve onnxruntime-web same-origin
# from the compute asset directory without a bundler or import map.
sed -e 's|"onnxruntime-web/webgpu"|"./ort.webgpu.bundle.min.mjs"|g' \
    -e 's|"onnxruntime-common"|"./ort.webgpu.bundle.min.mjs"|g' \
  "${TMP_DIR}/package/dist/transformers.web.min.js" > "${TMP_DIR}/transformers.web.min.js"
if grep -q '"onnxruntime-' "${TMP_DIR}/transformers.web.min.js"; then
  echo "error: unresolved bare onnxruntime-* specifier remains in transformers.web.min.js" >&2
  exit 1
fi
rm -rf "${TMP_DIR}/package"

echo "Fetching onnxruntime-web@${ORT_VERSION}..."
curl -fsSL "https://registry.npmjs.org/onnxruntime-web/-/onnxruntime-web-${ORT_VERSION}.tgz" \
  -o "${TMP_DIR}/ort.tgz"
tar -xzf "${TMP_DIR}/ort.tgz" -C "$TMP_DIR" \
  package/dist/ort.webgpu.bundle.min.mjs \
  package/dist/ort-wasm-simd-threaded.mjs \
  package/dist/ort-wasm-simd-threaded.wasm
verify_sha256 "${TMP_DIR}/package/dist/ort.webgpu.bundle.min.mjs" "$SHA_ORT_BUNDLE"
verify_sha256 "${TMP_DIR}/package/dist/ort-wasm-simd-threaded.mjs" "$SHA_ORT_MJS"
verify_sha256 "${TMP_DIR}/package/dist/ort-wasm-simd-threaded.wasm" "$SHA_ORT_WASM"

cp "${TMP_DIR}/transformers.web.min.js" "${STAGE_DIR}/transformers.web.min.js"
cp "${TMP_DIR}/package/dist/ort.webgpu.bundle.min.mjs" "${STAGE_DIR}/ort.webgpu.bundle.min.mjs"
cp "${TMP_DIR}/package/dist/ort-wasm-simd-threaded.mjs" "${STAGE_DIR}/ort-wasm-simd-threaded.mjs"
cp "${TMP_DIR}/package/dist/ort-wasm-simd-threaded.wasm" "${STAGE_DIR}/ort-wasm-simd-threaded.wasm"

BACKUP_DIR=""
if [ -e "$OUT_DIR" ]; then
  BACKUP_DIR="${PARENT_DIR}/.speech-runtime.prev.$$"
  rm -rf "$BACKUP_DIR"
  mv "$OUT_DIR" "$BACKUP_DIR"
fi
if ! mv "$STAGE_DIR" "$OUT_DIR"; then
  if [ -n "$BACKUP_DIR" ] && [ -e "$BACKUP_DIR" ]; then
    mv "$BACKUP_DIR" "$OUT_DIR" || true
  fi
  exit 1
fi
STAGE_DIR=""
if [ -n "$BACKUP_DIR" ] && [ -e "$BACKUP_DIR" ]; then
  rm -rf "$BACKUP_DIR"
fi

echo "Whisper runtime verified (SHA-256) and installed to ${OUT_DIR}:"
ls -lh "$OUT_DIR"
