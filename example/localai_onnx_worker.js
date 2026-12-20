// On-device image classification worker (Transformers.js + ONNX Runtime Web).
const COMPUTE_PREFIX = '/__gofastr/compute/';
const WORKER_COMPUTE_DIR = (() => {
  try {
    const p = new URL(self.location.href).pathname;
    const idx = p.lastIndexOf('/');
    const dir = idx >= 0 ? p.slice(0, idx + 1) : COMPUTE_PREFIX;
    if (dir.endsWith(COMPUTE_PREFIX)) return dir;
  } catch (_) {}
  return COMPUTE_PREFIX;
})();
const ASSET_NAME_RE = /^[a-z0-9_-]{1,64}$/;
const MODEL_NAME_RE = /^[A-Za-z0-9._-]+$/;

let pipePromise = null;
let loadedKey = '';
let loadedRawImage = null;
let runChain = Promise.resolve();

function normalizeComputeBase(raw, label) {
  if (typeof raw !== 'string' || !raw.startsWith(WORKER_COMPUTE_DIR)) {
    throw new Error('vision-onnx: invalid ' + label);
  }
  const rest = raw.slice(WORKER_COMPUTE_DIR.length);
  const name = rest.endsWith('/') ? rest.slice(0, -1) : rest;
  if (!ASSET_NAME_RE.test(name)) {
    throw new Error('vision-onnx: invalid ' + label);
  }
  return WORKER_COMPUTE_DIR + name + '/';
}

function validateModel(raw) {
  if (typeof raw !== 'string' || !MODEL_NAME_RE.test(raw) || raw === '.' || raw === '..') {
    throw new Error('vision-onnx: invalid model name');
  }
  return raw;
}

async function ensurePipeline(model, cfg, report) {
  const runtimeBase = normalizeComputeBase(cfg && cfg.runtimeBase, 'config.runtimeBase');
  const modelsBase = normalizeComputeBase(cfg && cfg.modelsBase, 'config.modelsBase');
  const cleanModel = validateModel(model || 'mobilenetv4');
  const key = runtimeBase + '\0' + modelsBase + '\0' + cleanModel;

  if (pipePromise && loadedKey === key) return pipePromise;
  loadedKey = key;
  pipePromise = (async () => {
    const tf = await import(runtimeBase + 'transformers.web.min.js');
    if (typeof tf.RawImage !== 'function' || typeof tf.pipeline !== 'function') {
      throw new Error('vision-onnx: Transformers.js runtime missing RawImage/pipeline (set GOFASTR_SPEECH_RUNTIME_DIR)');
    }
    tf.env.allowRemoteModels = false;
    tf.env.allowLocalModels = true;
    tf.env.useBrowserCache = false;
    tf.env.useWasmCache = false;
    tf.env.localModelPath = modelsBase;
    if (tf.env.backends && tf.env.backends.onnx && tf.env.backends.onnx.wasm) {
      tf.env.backends.onnx.wasm.wasmPaths = {
        mjs: runtimeBase + 'ort-wasm-simd-threaded.mjs',
        wasm: runtimeBase + 'ort-wasm-simd-threaded.wasm',
      };
      tf.env.backends.onnx.wasm.numThreads = 1;
      tf.env.backends.onnx.wasm.proxy = false;
    }
    loadedRawImage = tf.RawImage;
    return tf.pipeline('image-classification', cleanModel, {
      dtype: 'fp16',
      device: 'wasm',
      local_files_only: true,
      progress_callback: (ev) => {
        if (ev) report(ev);
      },
    });
  })().catch((err) => {
    pipePromise = null;
    loadedKey = '';
    loadedRawImage = null;
    throw err;
  });
  return pipePromise;
}

self.onmessage = (event) => {
  const { id, fn, payload } = (event && event.data) || {};
  if (id === undefined) return;
  if (fn !== 'classify') {
    self.postMessage({ id, ok: false, error: 'unknown fn: ' + fn });
    return;
  }
  const report = (progress) => self.postMessage({ id, progress });
  const run = async () => {
    const { rgba, width, height, model, config, topk } = payload || {};
    if (!(rgba instanceof ArrayBuffer)) throw new Error('vision-onnx: missing RGBA ArrayBuffer');
    if (!Number.isInteger(width) || !Number.isInteger(height) || width <= 0 || height <= 0) {
      throw new Error('vision-onnx: invalid image dimensions');
    }
    if (rgba.byteLength !== width * height * 4) {
      throw new Error('vision-onnx: RGBA buffer size mismatch');
    }
    const clf = await ensurePipeline(model || 'mobilenetv4', config, report);
    if (typeof loadedRawImage !== 'function') {
      throw new Error('vision-onnx: RawImage unavailable');
    }
    report({ status: 'running' });
    const t0 = performance.now();
    const img = new loadedRawImage(new Uint8ClampedArray(rgba), width, height, 4).rgb();
    const out = await clf(img, { topk: topk || 5 });
    const ms = Math.round(performance.now() - t0);
    return { labels: Array.isArray(out) ? out : [], ms };
  };

  runChain = runChain.then(run, run).then(
    (result) => self.postMessage({ id, ok: true, result }),
    (err) => self.postMessage({ id, ok: false, error: String((err && err.message) || err) })
  );
};
