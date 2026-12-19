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

let transformersMod = null;
let loadedRuntimeBase = '';
const pipelines = new Map();

async function loadTransformers(runtimeBase) {
  if (transformersMod && loadedRuntimeBase === runtimeBase) {
    return transformersMod;
  }
  const base = runtimeBase.endsWith('/') ? runtimeBase : runtimeBase + '/';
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
  transformersMod = mod;
  loadedRuntimeBase = runtimeBase;
  return mod;
}

async function getPipeline(id, model, config) {
  const runtimeBase = config && config.runtimeBase;
  const modelsBase = config && config.modelsBase;
  if (!runtimeBase) {
    throw new Error('speech-whisper: missing config.runtimeBase');
  }
  if (!modelsBase) {
    throw new Error('speech-whisper: missing config.modelsBase');
  }
  const key = modelsBase + '\0' + model;
  if (pipelines.has(key)) {
    return pipelines.get(key);
  }
  const mod = await loadTransformers(runtimeBase);
  mod.env.localModelPath = modelsBase.endsWith('/') ? modelsBase : modelsBase + '/';

  const pipePromise = mod.pipeline('automatic-speech-recognition', model, {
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
  pipelines.set(key, pipePromise);
  try {
    return await pipePromise;
  } catch (err) {
    pipelines.delete(key);
    throw err;
  }
}

self.onmessage = async (event) => {
  const { id, fn, payload } = event.data || {};
  if (fn !== 'transcribe') {
    self.postMessage({ id, ok: false, error: 'speech-whisper: unknown fn ' + String(fn) });
    return;
  }
  try {
    const cfg = (payload && payload.config) || {};
    const model = (payload && payload.model) || cfg.model || '';
    if (!model) {
      throw new Error('speech-whisper: no model configured');
    }
    const audioBuf = payload && payload.audio;
    if (!(audioBuf instanceof ArrayBuffer) || audioBuf.byteLength === 0) {
      throw new Error('speech-whisper: empty audio buffer');
    }
    const samples = new Float32Array(audioBuf);
    const transcriber = await getPipeline(id, model, cfg);
    self.postMessage({ id, progress: { status: 'transcribing' } });

    const opts = {};
    const lang = (payload && payload.language) || cfg.language || '';
    if (lang && !model.endsWith('.en')) {
      opts.language = lang;
      opts.task = 'transcribe';
    }
    const out = await transcriber(samples, opts);
    const text = out && typeof out.text === 'string' ? out.text.trim() : '';
    self.postMessage({ id, ok: true, result: { text } });
  } catch (err) {
    self.postMessage({ id, ok: false, error: err && err.message ? err.message : String(err) });
  }
};
