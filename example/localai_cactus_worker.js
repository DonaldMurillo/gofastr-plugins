// Unified Cactus Compute WASM worker for GoFastr core-ui/compute.
// Lazily loads mirage.cact (vision), whistle.cact (speech), and needle3.cact (tools)
// into a single 1.4 MB single-threaded cactus.wasm instance.
const WORKER_COMPUTE_DIR = new URL('.', self.location.href).href;
const DEFAULT_RUNTIME_BASE = WORKER_COMPUTE_DIR + 'cactus-runtime/';
const DEFAULT_MODELS_BASE = WORKER_COMPUTE_DIR + 'cactus-models/';

let runtimePromise = null;
const loadedFiles = new Set();
let runChain = Promise.resolve();
let scriptsLoaded = false;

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

function writeCString(mod, str) {
  const bytes = new TextEncoder().encode(str || '');
  const ptr = mod._malloc(bytes.length + 1);
  mod.HEAPU8.set(bytes, ptr);
  mod.HEAPU8[ptr + bytes.length] = 0;
  return ptr;
}

async function ensureRuntime(runtimeBase, report) {
  const base = isValidBase(runtimeBase)
    ? (runtimeBase.endsWith('/') ? runtimeBase : runtimeBase + '/')
    : DEFAULT_RUNTIME_BASE;
  if (!runtimePromise) {
    runtimePromise = (async () => {
      if (!scriptsLoaded) {
        importScripts(base + 'cactus.js');
        scriptsLoaded = true;
      }
      const wasmBinary = await fetchWithProgress(base + 'cactus.wasm', 'cactus.wasm', report);
      return createCactus({ wasmBinary });
    })().catch((err) => {
      runtimePromise = null;
      throw err;
    });
  }
  return runtimePromise;
}

async function ensureModel(mod, modelsBase, modelFile, report) {
  const base = isValidBase(modelsBase)
    ? (modelsBase.endsWith('/') ? modelsBase : modelsBase + '/')
    : DEFAULT_MODELS_BASE;
  const url = base + modelFile;
  if (loadedFiles.has(url)) return;
  const bytes = await fetchWithProgress(url, modelFile, report);
  const ptr = mod._malloc(bytes.length);
  try {
    mod.HEAPU8.set(bytes, ptr);
    const rc = mod._cactus_load(ptr, BigInt(bytes.length));
    if (rc !== 0) {
      const msg = mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_load failed: ' + rc);
      throw new Error(msg);
    }
    loadedFiles.add(url);
  } finally {
    mod._free(ptr);
  }
}

async function handleDescribe(payload, report) {
  const { rgb, width, height, modelFile, language, options, config } = payload || {};
  if (!rgb || !width || !height) throw new Error('missing image pixels');
  const mod = await ensureRuntime(config && config.runtimeBase, report);
  await ensureModel(mod, config && config.modelsBase, modelFile || 'mirage.cact', report);
  report({ status: 'running' });
  const t0 = performance.now();
  const pixels = new Uint8Array(rgb);
  const rgbPtr = mod._malloc(pixels.length);
  const optPtr = writeCString(mod, options || '');
  const langPtr = writeCString(mod, language || 'en');
  const kwPtr = writeCString(mod, '');
  const outCap = 65536;
  const outPtr = mod._malloc(outCap);
  try {
    mod.HEAPU8.set(pixels, rgbPtr);
    const n = mod._cactus_describe(rgbPtr, width, height, optPtr, langPtr, kwPtr, outPtr, outCap);
    if (n < 0) {
      throw new Error(mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_describe failed: ' + n));
    }
    const raw = mod.UTF8ToString(outPtr);
    const ms = Math.round(performance.now() - t0);
    let parsed = null;
    try { parsed = JSON.parse(raw); } catch (_) { parsed = { raw }; }
    return { parsed, raw, ms };
  } finally {
    mod._free(rgbPtr);
    mod._free(optPtr);
    mod._free(langPtr);
    mod._free(kwPtr);
    mod._free(outPtr);
  }
}

async function handleTranscribe(payload, report) {
  const { audio, language, model } = payload || {};
  if (!audio) throw new Error('missing audio buffer');
  const mod = await ensureRuntime(DEFAULT_RUNTIME_BASE, report);
  const file = (typeof model === 'string' && model.endsWith('.cact')) ? model : 'whistle.cact';
  await ensureModel(mod, DEFAULT_MODELS_BASE, file, report);
  report({ status: 'transcribing' });
  const pcm = new Float32Array(audio);
  const pcmPtr = mod._malloc(pcm.byteLength);
  const langPtr = writeCString(mod, language || 'en');
  const kwPtr = writeCString(mod, '');
  const outCap = 65536;
  const outPtr = mod._malloc(outCap);
  try {
    mod.HEAPU8.set(new Uint8Array(pcm.buffer, pcm.byteOffset, pcm.byteLength), pcmPtr);
    const rc = mod._cactus_transcribe(pcmPtr, pcm.length, langPtr, kwPtr, 1, outPtr, outCap);
    if (rc < 0) {
      throw new Error(mod.UTF8ToString(mod._cactus_last_error()) || ('cactus_transcribe failed: ' + rc));
    }
    const raw = mod.UTF8ToString(outPtr);
    let parsed = null;
    try { parsed = JSON.parse(raw); } catch (_) { parsed = { text: raw }; }
    return { text: (parsed && typeof parsed.text === 'string' ? parsed.text : '').trim(), raw: parsed };
  } finally {
    mod._free(pcmPtr);
    mod._free(langPtr);
    mod._free(kwPtr);
    mod._free(outPtr);
  }
}

async function handleComplete(payload, report) {
  const { prompt, systemPrompt, tools, maxTokens, modelFile, config } = payload || {};
  if (!prompt) throw new Error('missing prompt');
  const mod = await ensureRuntime(config && config.runtimeBase, report);
  await ensureModel(mod, config && config.modelsBase, modelFile || 'needle3.cact', report);
  report({ status: 'running' });
  const t0 = performance.now();
  const sysPtr = writeCString(mod, systemPrompt || 'You are a helpful assistant.');
  const toolsPtr = writeCString(mod, typeof tools === 'string' ? tools : JSON.stringify(tools || []));
  const emptyPtr = writeCString(mod, '');
  const inPtr = writeCString(mod, prompt);
  const outCap = 65536;
  const outPtr = mod._malloc(outCap);
  try {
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
    let parsed = null;
    try { parsed = JSON.parse(raw); } catch (_) { parsed = { raw }; }
    return { parsed, raw, ms };
  } finally {
    mod._free(sysPtr);
    mod._free(toolsPtr);
    mod._free(emptyPtr);
    mod._free(inPtr);
    mod._free(outPtr);
  }
}

self.onmessage = ({ data: { id, fn, payload } }) => {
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
