// On-device Whisper speech-to-text compute worker for GoFastr.
//
// Loaded as an ES module worker via core-ui/compute:
//   compute.RegisterWorkerWithOptions("speech-whisper", ..., WorkerOptions{Module: true, Timeout: NoTimeout})
//
// Expects task messages from framework/ui's built-in dictate behaviour:
//   { id, fn: "transcribe", payload: { audio: ArrayBuffer, model, language, config } }
// where config carries same-origin compute FS bases:
//   { runtimeBase: "/__gofastr/compute/speech-runtime/", modelsBase: "/__gofastr/compute/speech-models/", language?: string }
//
// Runs strictly same-origin with single-threaded WASM (no COEP, no WebGPU
// requirement, no blob-cached WASM factories under strict CSP).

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

const transformersLoads = new Map();
const pipelines = new Map();
let pipelineInitChain = Promise.resolve();
let transcribeChain = Promise.resolve();

function normalizeComputeBase(raw, label) {
  if (typeof raw !== 'string' || !raw.startsWith(WORKER_COMPUTE_DIR)) {
    throw new Error('speech-whisper: invalid ' + label);
  }
  const rest = raw.slice(WORKER_COMPUTE_DIR.length);
  const name = rest.endsWith('/') ? rest.slice(0, -1) : rest;
  if (!ASSET_NAME_RE.test(name)) {
    throw new Error('speech-whisper: invalid ' + label);
  }
  return WORKER_COMPUTE_DIR + name + '/';
}

function validateModel(raw) {
  if (typeof raw !== 'string' || !MODEL_NAME_RE.test(raw) || raw === '.' || raw === '..') {
    throw new Error('speech-whisper: invalid model name');
  }
  return raw;
}

function loadTransformers(runtimeBase) {
  const base = normalizeComputeBase(runtimeBase, 'config.runtimeBase');
  if (transformersLoads.has(base)) {
    return transformersLoads.get(base);
  }
  const loadPromise = (async () => {
    const mod = await import(base + 'transformers.web.min.js');
    const { env } = mod;
    env.allowRemoteModels = false;
    env.allowLocalModels = true;
    env.useBrowserCache = false;
    // Keep WASM factory imports on the same-origin /__gofastr/compute/ URL
    // rather than creating blob: URLs that strict worker CSP blocks.
    env.useWasmCache = false;
    if (env.backends && env.backends.onnx && env.backends.onnx.wasm) {
      env.backends.onnx.wasm.wasmPaths = {
        mjs: base + 'ort-wasm-simd-threaded.mjs',
        wasm: base + 'ort-wasm-simd-threaded.wasm',
      };
      env.backends.onnx.wasm.numThreads = 1;
      env.backends.onnx.wasm.proxy = false;
    }
    return mod;
  })();
  transformersLoads.set(base, loadPromise);
  loadPromise.catch(() => {
    if (transformersLoads.get(base) === loadPromise) {
      transformersLoads.delete(base);
    }
  });
  return loadPromise;
}

function getPipeline(id, model, config) {
  const runtimeBase = normalizeComputeBase(config && config.runtimeBase, 'config.runtimeBase');
  const modelsBase = normalizeComputeBase(config && config.modelsBase, 'config.modelsBase');
  const cleanModel = validateModel(model);
  const key = runtimeBase + '\0' + modelsBase + '\0' + cleanModel;
  if (pipelines.has(key)) {
    return pipelines.get(key);
  }
  // Insert the full initialization promise synchronously before any await so
  // concurrent requests for the same key share one load, and serialize
  // env.localModelPath mutations so distinct modelsBase values never race.
  const initPromise = new Promise((resolve, reject) => {
    pipelineInitChain = pipelineInitChain.then(async () => {
      const mod = await loadTransformers(runtimeBase);
      mod.env.localModelPath = modelsBase;
      return await mod.pipeline('automatic-speech-recognition', cleanModel, {
        device: 'wasm',
        dtype: 'q8',
        local_files_only: true,
        progress_callback: (info) => {
          if (!info) return;
          self.postMessage({
            id,
            progress: {
              status: info.status || 'download',
              file: info.file || '',
              progress: typeof info.progress === 'number' ? Math.round(info.progress) : undefined,
            },
          });
        },
      });
    }).then(resolve, reject);
  });
  pipelines.set(key, initPromise);
  initPromise.catch(() => {
    if (pipelines.get(key) === initPromise) {
      pipelines.delete(key);
    }
  });
  return initPromise;
}

function runSerialized(fn) {
  const run = transcribeChain.then(fn);
  transcribeChain = run.then(() => {}, () => {});
  return run;
}

self.onmessage = async (event) => {
  const { id, fn, payload } = event.data || {};
  if (fn !== 'transcribe') {
    self.postMessage({ id, ok: false, error: 'speech-whisper: unknown fn ' + String(fn) });
    return;
  }
  try {
    const cfg = (payload && payload.config) || {};
    const model = validateModel((payload && payload.model) || cfg.model || '');
    const audioBuf = payload && payload.audio;
    if (!(audioBuf instanceof ArrayBuffer) || audioBuf.byteLength === 0) {
      throw new Error('speech-whisper: empty audio buffer');
    }
    const samples = new Float32Array(audioBuf);
    const transcriber = await getPipeline(id, model, cfg);
    self.postMessage({ id, progress: { status: 'transcribing' } });

    const opts = {};
    const lang = (payload && payload.language) || cfg.language || '';
    if (lang && !model.toLowerCase().endsWith('.en')) {
      opts.language = lang;
      opts.task = 'transcribe';
    }
    // Single-threaded ONNX Runtime Web WASM rejects overlapping InferenceSession
    // runs ("Session already started"); serialize inference calls without
    // poisoning the queue on error.
    const out = await runSerialized(() => transcriber(samples, opts));
    const text = out && typeof out.text === 'string' ? out.text.trim() : '';
    self.postMessage({ id, ok: true, result: { text } });
  } catch (err) {
    self.postMessage({ id, ok: false, error: err && err.message ? err.message : String(err) });
  }
};
