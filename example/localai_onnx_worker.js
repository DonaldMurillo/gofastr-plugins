// On-device image classification worker (Transformers.js + ONNX Runtime Web).
const WORKER_COMPUTE_DIR = new URL('.', self.location.href).href;
let pipePromise = null;
let loadedModel = '';
let loadedRawImage = null;
let runChain = Promise.resolve();

function isValidBase(base) {
  if (typeof base !== 'string' || !base) return false;
  try {
    const resolved = new URL(base, self.location.href);
    if (resolved.origin !== self.location.origin) return false;
    return resolved.href.startsWith(WORKER_COMPUTE_DIR);
  } catch (_) {
    return false;
  }
}

async function ensurePipeline(model, cfg, report) {
  if (!isValidBase(cfg && cfg.runtimeBase)) throw new Error('invalid config.runtimeBase');
  if (!isValidBase(cfg && cfg.modelsBase)) throw new Error('invalid config.modelsBase');
  const runtimeBase = cfg.runtimeBase.endsWith('/') ? cfg.runtimeBase : cfg.runtimeBase + '/';
  const modelsBase = cfg.modelsBase.endsWith('/') ? cfg.modelsBase : cfg.modelsBase + '/';

  if (pipePromise && loadedModel === model) return pipePromise;
  loadedModel = model;
  pipePromise = (async () => {
    const tf = await import(runtimeBase + 'transformers.web.min.js');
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
    return tf.pipeline('image-classification', model, {
      dtype: 'fp16',
      device: 'wasm',
      local_files_only: true,
      progress_callback: (ev) => {
        if (ev) report(ev);
      },
    });
  })().catch((err) => {
    pipePromise = null;
    loadedModel = '';
    throw err;
  });
  return pipePromise;
}

self.onmessage = ({ data: { id, fn, payload } }) => {
  if (fn !== 'classify') {
    self.postMessage({ id, ok: false, error: 'unknown fn: ' + fn });
    return;
  }
  const report = (progress) => self.postMessage({ id, progress });
  const run = async () => {
    const { rgba, width, height, model, config, topk } = payload || {};
    if (!rgba || !width || !height) throw new Error('missing image pixels');
    const clf = await ensurePipeline(model || 'mobilenetv4', config, report);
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
