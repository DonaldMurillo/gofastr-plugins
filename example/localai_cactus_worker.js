// Unified Cactus Compute WASM worker for GoFastr core-ui/compute.
// Lazily loads mirage.cact (vision), whistle.cact (speech), and needle3.cact (tools)
// into a single 1.4 MB single-threaded cactus.wasm instance.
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
const DEFAULT_RUNTIME_BASE = WORKER_COMPUTE_DIR + 'cactus-runtime/';
const DEFAULT_MODELS_BASE = WORKER_COMPUTE_DIR + 'cactus-models/';

let runtimePromise = null;
let loadedRuntimeBase = '';
const loadedFiles = new Set();
let runChain = Promise.resolve();
let scriptsLoadedBase = '';

function normalizeComputeBase(raw, defaultBase, label) {
  if (raw === undefined || raw === null || raw === '') return defaultBase;
  if (typeof raw !== 'string' || !raw.startsWith(WORKER_COMPUTE_DIR)) {
    throw new Error('vision-cactus: invalid ' + label);
  }
  const rest = raw.slice(WORKER_COMPUTE_DIR.length);
  const name = rest.endsWith('/') ? rest.slice(0, -1) : rest;
  if (!ASSET_NAME_RE.test(name)) {
    throw new Error('vision-cactus: invalid ' + label);
  }
  return WORKER_COMPUTE_DIR + name + '/';
}

function validateModelFile(raw) {
  if (typeof raw !== 'string' || !MODEL_NAME_RE.test(raw) || raw === '.' || raw === '..') {
    throw new Error('vision-cactus: invalid model file');
  }
  return raw;
}

function mustMalloc(mod, n) {
  const ptr = mod._malloc(n);
  if (!ptr) throw new Error('vision-cactus: WASM out of memory (' + n + ' bytes)');
  return ptr;
}

function writeCString(mod, str) {
  const bytes = new TextEncoder().encode(str || '');
  const ptr = mustMalloc(mod, bytes.length + 1);
  mod.HEAPU8.set(bytes, ptr);
  mod.HEAPU8[ptr + bytes.length] = 0;
  return ptr;
}

async function fetchWithProgress(url, fileLabel, report) {
  const res = await fetch(url);
  if (!res.ok) throw new Error('failed to fetch ' + fileLabel + ' (HTTP ' + res.status + ')');
  const total = Number(res.headers.get('content-length')) || 0;
  if (!res.body || !total) {
    report({ status: 'progress', file: fileLabel, progress: 50 });
    const buf = new Uint8Array(await res.arrayBuffer());
    report({ status: 'progress', file: fileLabel, progress: 100 });
    return buf;
  }
  const reader = res.body.getReader();
  const chunks = [];
  let loaded = 0;
  let lastPct = -1;
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    chunks.push(value);
    loaded += value.byteLength;
    const pct = Math.min(100, Math.round((loaded / total) * 100));
    if (pct !== lastPct) {
      lastPct = pct;
      report({ status: 'progress', file: fileLabel, progress: pct });
    }
  }
  const out = new Uint8Array(loaded);
  let offset = 0;
  for (const c of chunks) {
    out.set(c, offset);
    offset += c.byteLength;
  }
  return out;
}

async function ensureRuntime(runtimeBase, report) {
  const base = normalizeComputeBase(runtimeBase, DEFAULT_RUNTIME_BASE, 'config.runtimeBase');
  if (runtimePromise && loadedRuntimeBase === base) return runtimePromise;
  if (runtimePromise && loadedRuntimeBase !== base) {
    throw new Error('vision-cactus: runtime already loaded from ' + loadedRuntimeBase);
  }
  if (scriptsLoadedBase && scriptsLoadedBase !== base) {
    throw new Error('vision-cactus: script already loaded from ' + scriptsLoadedBase);
  }
  loadedRuntimeBase = base;
  runtimePromise = (async () => {
    if (!scriptsLoadedBase) {
      try {
        importScripts(base + 'cactus.js');
      } catch (err) {
        throw new Error('vision-cactus: failed to load cactus.js (set GOFASTR_CACTUS_RUNTIME_DIR): ' + String((err && err.message) || err));
      }
      scriptsLoadedBase = base;
    }
    const wasmBinary = await fetchWithProgress(base + 'cactus.wasm', 'cactus.wasm', report);
    return createCactus({ wasmBinary });
  })().catch((err) => {
    runtimePromise = null;
    loadedRuntimeBase = '';
    throw err;
  });
  return runtimePromise;
}

async function ensureModel(mod, modelsBase, modelFile, report) {
  const base = normalizeComputeBase(modelsBase, DEFAULT_MODELS_BASE, 'config.modelsBase');
  const file = validateModelFile(modelFile);
  const url = base + file;
  if (loadedFiles.has(url)) return;
  const bytes = await fetchWithProgress(url, file, report);
  let ptr = 0;
  try {
    ptr = mustMalloc(mod, bytes.length);
    mod.HEAPU8.set(bytes, ptr);
    const rc = mod._cactus_load(ptr, BigInt(bytes.length));
    if (rc !== 0) {
      const msg = mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_load failed: ' + rc);
      throw new Error(msg);
    }
    loadedFiles.add(url);
  } finally {
    if (ptr) mod._free(ptr);
  }
}

function parseCactusJSON(raw, op) {
  try {
    const parsed = JSON.parse(raw);
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      throw new Error('non-object response');
    }
    return parsed;
  } catch (_) {
    throw new Error('vision-cactus: ' + op + ' returned invalid JSON: ' + String(raw || '').slice(0, 120));
  }
}

async function handleDescribe(payload, report) {
  const { rgb, width, height, modelFile, language, options, config } = payload || {};
  if (!(rgb instanceof ArrayBuffer)) throw new Error('vision-cactus: missing RGB ArrayBuffer');
  if (!Number.isInteger(width) || !Number.isInteger(height) || width <= 0 || height <= 0) {
    throw new Error('vision-cactus: invalid image dimensions');
  }
  if (rgb.byteLength !== width * height * 3) {
    throw new Error('vision-cactus: RGB buffer size mismatch');
  }
  const mod = await ensureRuntime(config && config.runtimeBase, report);
  await ensureModel(mod, config && config.modelsBase, modelFile || 'mirage.cact', report);
  report({ status: 'running' });
  const t0 = performance.now();
  const pixels = new Uint8Array(rgb);
  const outCap = 65536;
  let rgbPtr = 0, optPtr = 0, langPtr = 0, kwPtr = 0, outPtr = 0;
  try {
    rgbPtr = mustMalloc(mod, pixels.length);
    optPtr = writeCString(mod, options || '');
    langPtr = writeCString(mod, language || 'en');
    kwPtr = writeCString(mod, '');
    outPtr = mustMalloc(mod, outCap);
    mod.HEAPU8.set(pixels, rgbPtr);
    const n = mod._cactus_describe(rgbPtr, width, height, optPtr, langPtr, kwPtr, outPtr, outCap);
    if (n < 0) {
      throw new Error(mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_describe failed: ' + n));
    }
    const raw = mod.UTF8ToString(outPtr);
    const ms = Math.round(performance.now() - t0);
    const parsed = parseCactusJSON(raw, 'describe');
    return { parsed, raw, ms };
  } finally {
    if (rgbPtr) mod._free(rgbPtr);
    if (optPtr) mod._free(optPtr);
    if (langPtr) mod._free(langPtr);
    if (kwPtr) mod._free(kwPtr);
    if (outPtr) mod._free(outPtr);
  }
}

async function handleTranscribe(payload, report) {
  const { audio, language, model } = payload || {};
  if (!(audio instanceof ArrayBuffer) || audio.byteLength === 0 || audio.byteLength % 4 !== 0) {
    throw new Error('vision-cactus: invalid Float32 PCM audio buffer');
  }
  const mod = await ensureRuntime(DEFAULT_RUNTIME_BASE, report);
  const file = (typeof model === 'string' && model.endsWith('.cact'))
    ? validateModelFile(model)
    : 'whistle.cact';
  await ensureModel(mod, DEFAULT_MODELS_BASE, file, report);
  report({ status: 'transcribing' });
  const pcm = new Float32Array(audio);
  const outCap = 65536;
  let pcmPtr = 0, langPtr = 0, kwPtr = 0, outPtr = 0;
  try {
    pcmPtr = mustMalloc(mod, pcm.byteLength);
    langPtr = writeCString(mod, language || 'en');
    kwPtr = writeCString(mod, '');
    outPtr = mustMalloc(mod, outCap);
    mod.HEAPU8.set(new Uint8Array(pcm.buffer, pcm.byteOffset, pcm.byteLength), pcmPtr);
    const rc = mod._cactus_transcribe(pcmPtr, pcm.length, langPtr, kwPtr, 1, outPtr, outCap);
    if (rc < 0) {
      throw new Error(mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_transcribe failed: ' + rc));
    }
    const raw = mod.UTF8ToString(outPtr);
    const parsed = parseCactusJSON(raw, 'transcribe');
    return { text: (typeof parsed.text === 'string' ? parsed.text : '').trim(), raw: parsed };
  } finally {
    if (pcmPtr) mod._free(pcmPtr);
    if (langPtr) mod._free(langPtr);
    if (kwPtr) mod._free(kwPtr);
    if (outPtr) mod._free(outPtr);
  }
}

async function handleComplete(payload, report) {
  const { prompt, systemPrompt, tools, maxTokens, modelFile, config } = payload || {};
  if (typeof prompt !== 'string' || !prompt.trim()) throw new Error('vision-cactus: missing prompt');
  const mod = await ensureRuntime(config && config.runtimeBase, report);
  await ensureModel(mod, config && config.modelsBase, modelFile || 'needle3.cact', report);
  report({ status: 'running' });
  const t0 = performance.now();
  const outCap = 65536;
  let sysPtr = 0, toolsPtr = 0, emptyPtr = 0, inPtr = 0, outPtr = 0;
  try {
    sysPtr = writeCString(mod, systemPrompt || 'You are a helpful assistant.');
    toolsPtr = writeCString(mod, typeof tools === 'string' ? tools : JSON.stringify(tools || []));
    emptyPtr = writeCString(mod, '');
    inPtr = writeCString(mod, prompt);
    outPtr = mustMalloc(mod, outCap);
    if (typeof mod._cactus_reset === 'function') mod._cactus_reset();
    const irc = mod._cactus_init(sysPtr, toolsPtr, emptyPtr);
    if (irc < 0) {
      throw new Error(mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_init failed: ' + irc));
    }
    const crc = mod._cactus_complete(inPtr, 0, 0, maxTokens || 192, outPtr, outCap);
    if (crc < 0) {
      throw new Error(mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_complete failed: ' + crc));
    }
    const raw = mod.UTF8ToString(outPtr);
    const ms = Math.round(performance.now() - t0);
    const parsed = parseCactusJSON(raw, 'complete');
    return { parsed, raw, ms };
  } finally {
    if (sysPtr) mod._free(sysPtr);
    if (toolsPtr) mod._free(toolsPtr);
    if (emptyPtr) mod._free(emptyPtr);
    if (inPtr) mod._free(inPtr);
    if (outPtr) mod._free(outPtr);
  }
}

self.onmessage = (event) => {
  const { id, fn, payload } = (event && event.data) || {};
  if (id === undefined) return;
  const report = (progress) => self.postMessage({ id, progress });
  const run = async () => {
    if (fn === 'describe') return handleDescribe(payload, report);
    if (fn === 'transcribe') return handleTranscribe(payload, report);
    if (fn === 'complete') return handleComplete(payload, report);
    throw new Error('unknown fn: ' + fn);
  };
  runChain = runChain.then(run, run).then(
    (result) => self.postMessage({ id, ok: true, result }),
    (err) => self.postMessage({ id, ok: false, error: String((err && err.message) || err) })
  );
};
