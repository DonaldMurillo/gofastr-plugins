// Demand-loaded client behaviour for the /local-ai one-page demo.
(() => {
  'use strict';
  const NS = window.__gofastr = window.__gofastr || {};
  if (NS.loadedModules && NS.loadedModules['example-local-ai']) return;
  (NS.loadedModules = NS.loadedModules || {})['example-local-ai'] = true;

  const wired = new WeakSet();
  const allTones = ['fui-badge--neutral', 'fui-badge--info', 'fui-badge--warning', 'fui-badge--success', 'fui-badge--danger'];

  const setBadge = (el, text, tone) => {
    if (!el) return;
    el.classList.remove(...allTones);
    el.classList.add('fui-badge--' + tone);
    el.textContent = text;
  };

  const setMeter = (wrap, pct, text) => {
    if (!wrap) return;
    const bar = wrap.querySelector('progress');
    const desc = wrap.querySelector('.fui-progress__desc');
    if (bar) {
      if (pct === null) bar.removeAttribute('value');
      else bar.value = Math.max(0, Math.min(100, Math.round(pct)));
    }
    if (desc && text !== undefined) desc.textContent = text;
  };

  const readConfig = () => {
    const el = document.getElementById('gofastr-local-ai');
    try { return el ? JSON.parse(el.textContent || '{}') : {}; } catch (_) { return {}; }
  };

  const safeHref = (raw) => {
    try {
      const u = new URL(String(raw || ''), location.href);
      if (u.protocol === 'https:' || u.protocol === 'http:') return u.href;
    } catch (_) {}
    return null;
  };

  const renderAttribution = (el, sample, errMsg) => {
    if (!el) return;
    el.textContent = '';
    if (errMsg) {
      el.textContent = errMsg;
      return;
    }
    if (!sample) {
      el.textContent = 'Local upload — processed only in your browser.';
      return;
    }
    const link = (href, text) => {
      const clean = safeHref(href);
      if (!clean) return document.createTextNode(String(text || ''));
      const a = document.createElement('a');
      a.href = clean;
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      a.textContent = text;
      return a;
    };
    el.append(
      'Photo: ',
      link(sample.sourceUrl, sample.title),
      ' by ' + sample.creator + ' (',
      link(sample.licenseUrl, sample.license),
      ') via ',
      link('https://openverse.org', 'Openverse'),
      ', served same-origin.'
    );
  };

  const drawBoxes = (canvas, baseImageData, objects, texts) => {
    const ctx = canvas.getContext('2d');
    if (baseImageData) ctx.putImageData(baseImageData, 0, 0);
    const w = canvas.width, h = canvas.height;
    ctx.lineWidth = 2;
    ctx.font = 'bold 12px system-ui, sans-serif';
    ctx.textAlign = 'left';
    ctx.textBaseline = 'top';
    const paint = (list, stroke, fill, labelFn) => {
      if (!Array.isArray(list)) return;
      list.forEach((obj) => {
        if (!obj || !Array.isArray(obj.bbox) || obj.bbox.length < 4) return;
        const [x1, y1, x2, y2] = obj.bbox;
        const rx = (x1 / 1000) * w;
        const ry = (y1 / 1000) * h;
        const rw = ((x2 - x1) / 1000) * w;
        const rh = ((y2 - y1) / 1000) * h;
        ctx.strokeStyle = stroke;
        ctx.strokeRect(rx, ry, rw, rh);
        const label = labelFn(obj);
        const tw = ctx.measureText(label).width + 10;
        const lx = Math.max(0, Math.min(w - tw, rx));
        const ly = ry >= 18 ? ry - 18 : ry + 2;
        ctx.fillStyle = fill;
        ctx.fillRect(lx, ly, tw, 18);
        ctx.fillStyle = '#ffffff';
        ctx.fillText(label, lx + 5, ly + 3);
      });
    };
    paint(objects, '#22c55e', '#15803d', (o) => (o.name || 'object') + (typeof o.score === 'number' ? ' ' + Math.round(o.score * 100) + '%' : ''));
    paint(texts, '#f59e0b', '#b45309', (t) => 'OCR: ' + (t.string || ''));
  };

  const isAbortErr = (err) => !!(err && (err.name === 'AbortError' || /abort/i.test(String(err.message || ''))));

  const wire = (root) => {
    if (!root || wired.has(root)) return;
    const canvas = root.querySelector('#vision-canvas');
    const attrEl = root.querySelector('#vision-attribution');
    const fileInput = root.querySelector('#vision-upload input[type="file"]') || root.querySelector('#vision-upload');
    const runBothBtn = root.querySelector('#vision-run-both');
    const onnxBadge = root.querySelector('#onnx-state');
    const onnxMeter = root.querySelector('#onnx-meter');
    const onnxOut = root.querySelector('#onnx-output code') || root.querySelector('#onnx-output pre');
    const cactusBadge = root.querySelector('#cactus-state');
    const cactusMeter = root.querySelector('#cactus-meter');
    const cactusOut = root.querySelector('#cactus-output code') || root.querySelector('#cactus-output pre');
    if (!canvas || !runBothBtn) return;
    wired.add(root);

    let baseImageData = null;
    let imageGen = 0;
    let imageReady = Promise.resolve();
    let releasePendingImage = null;
    let visionAbort = null;
    let needleAbort = null;
    const active = () => root.isConnected;

    const resetVisionCards = () => {
      const av = (readConfig().available) || {};
      if (av.onnx !== false) {
        setBadge(onnxBadge, 'idle', 'neutral');
        setMeter(onnxMeter, 0, 'Ready');
        if (onnxOut) onnxOut.textContent = 'Click Analyze image…';
      }
      if (av.mirage !== false) {
        setBadge(cactusBadge, 'idle', 'neutral');
        setMeter(cactusMeter, 0, 'Ready');
        if (cactusOut) cactusOut.textContent = 'Click Analyze image…';
      }
    };

    const clearCanvas = () => {
      const ctx = canvas.getContext('2d');
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      baseImageData = null;
    };

    const releaseImageLoad = () => {
      if (releasePendingImage) {
        const fn = releasePendingImage;
        releasePendingImage = null;
        fn();
      }
    };

    const cancelVision = () => {
      if (visionAbort) {
        visionAbort.abort();
        visionAbort = null;
      }
    };

    const cancelAll = () => {
      cancelVision();
      releaseImageLoad();
      if (needleAbort) {
        needleAbort.abort();
        needleAbort = null;
      }
    };

    const onLeave = () => {
      cancelAll();
      if (!active()) {
        window.removeEventListener('gofastr:navigate', onLeave);
        window.removeEventListener('pagehide', onLeave);
      }
    };
    window.addEventListener('gofastr:navigate', onLeave);
    window.addEventListener('pagehide', onLeave);

    const drawImgToCanvas = (img) => {
      const maxSide = 600;
      const scale = Math.min(1, maxSide / Math.max(img.naturalWidth || 1, img.naturalHeight || 1));
      canvas.width = Math.max(1, Math.round(img.naturalWidth * scale));
      canvas.height = Math.max(1, Math.round(img.naturalHeight * scale));
      const ctx = canvas.getContext('2d');
      ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      baseImageData = ctx.getImageData(0, 0, canvas.width, canvas.height);
    };

    const loadImage = (src, sampleMeta, revokeAfter) => {
      const gen = ++imageGen;
      cancelVision();
      releaseImageLoad();
      clearCanvas();
      resetVisionCards();
      renderAttribution(attrEl, sampleMeta);
      const p = new Promise((resolve, reject) => {
        let settled = false;
        const finish = (ok, err) => {
          if (settled) return;
          settled = true;
          if (releasePendingImage === release) releasePendingImage = null;
          if (ok) resolve();
          else reject(err);
        };
        const release = () => finish(true);
        releasePendingImage = release;
        const img = new Image();
        img.onload = () => {
          if (revokeAfter) URL.revokeObjectURL(src);
          if (gen !== imageGen || !active()) { finish(true); return; }
          drawImgToCanvas(img);
          finish(true);
        };
        img.onerror = () => {
          if (revokeAfter) URL.revokeObjectURL(src);
          if (gen !== imageGen || !active()) { finish(true); return; }
          clearCanvas();
          const msg = 'Could not decode the selected image. Choose a PNG, JPEG, or WebP file.';
          renderAttribution(attrEl, null, msg);
          finish(false, new Error(msg));
        };
        img.src = src;
      });
      // Prevent unhandled rejection if load fails before Analyze is clicked.
      p.catch(() => {});
      imageReady = p;
      return p;
    };

    const loadURL = (url, sampleMeta) => loadImage(url, sampleMeta, false);
    const loadFile = (file) => {
      if (!file) return;
      loadImage(URL.createObjectURL(file), null, true);
    };

    const cfg = readConfig();
    const samplesById = new Map((cfg.samples || []).map((s) => [s.id, s]));
    const first = samplesById.get('dog') || (cfg.samples && cfg.samples[0]);
    if (first) loadURL(first.url, first);

    for (const [id, sample] of samplesById) {
      const btn = root.querySelector('#vision-sample-' + id);
      if (btn) btn.addEventListener('click', () => loadURL(sample.url, sample));
    }
    if (fileInput) {
      fileInput.addEventListener('change', () => {
        if (fileInput.files && fileInput.files[0]) loadFile(fileInput.files[0]);
      });
    }

    const extractPixels = () => {
      if (!baseImageData) throw new Error('No decoded image available — pick a sample or upload a valid image.');
      const { data, width, height } = baseImageData;
      const rgba = new Uint8ClampedArray(data);
      const rgb = new Uint8Array(width * height * 3);
      for (let i = 0, j = 0; i < data.length; i += 4, j += 3) {
        rgb[j] = data[i];
        rgb[j + 1] = data[i + 1];
        rgb[j + 2] = data[i + 2];
      }
      return { rgba, rgb, width, height };
    };

    const runOnnx = async (curCfg, rgba, width, height, runGen, signal) => {
      if (curCfg.available && curCfg.available.onnx === false) {
        setBadge(onnxBadge, 'unavailable', 'neutral');
        setMeter(onnxMeter, 0, 'Set GOFASTR_SPEECH_RUNTIME_DIR and GOFASTR_VISION_MODEL_DIR');
        if (onnxOut) onnxOut.textContent = 'Unavailable: ONNX runtime or mobilenetv4 weights not mounted.';
        return;
      }
      setBadge(onnxBadge, 'loading', 'info');
      setMeter(onnxMeter, null, 'Starting ONNX worker…');
      try {
        const res = await NS.compute.task(curCfg.onnxWorker, 'classify', {
          rgba: rgba.buffer,
          width,
          height,
          model: curCfg.onnxModel,
          config: curCfg.onnxConfig,
          topk: 5,
        }, {
          signal,
          transfer: [rgba.buffer],
          onProgress: (ev) => {
            if (!ev || runGen !== imageGen || !active()) return;
            if (ev.status === 'running') {
              setBadge(onnxBadge, 'running', 'warning');
              setMeter(onnxMeter, null, 'Running MobileNetV4…');
            } else if (typeof ev.progress === 'number') {
              const name = (ev.file || '').split('/').pop() || 'model';
              setBadge(onnxBadge, 'loading', 'info');
              setMeter(onnxMeter, ev.progress, 'Loading ' + name + ' · ' + Math.round(ev.progress) + '%');
            }
          },
        });
        if (runGen !== imageGen || !active()) return;
        const top = (res.labels || []).map((x, i) => (i + 1) + '. ' + x.label + ' (' + (x.score * 100).toFixed(1) + '%)');
        setBadge(onnxBadge, res.ms + ' ms', 'success');
        setMeter(onnxMeter, 100, (res.labels && res.labels[0]) ? res.labels[0].label : 'Done');
        if (onnxOut) onnxOut.textContent = top.length ? top.join('\n') : 'No predictions';
      } catch (err) {
        if (runGen !== imageGen || !active() || isAbortErr(err)) return;
        setBadge(onnxBadge, 'error', 'danger');
        setMeter(onnxMeter, 0, String((err && err.message) || err));
        if (onnxOut) onnxOut.textContent = 'Error: ' + String((err && err.message) || err);
      }
    };

    const runCactus = async (curCfg, rgb, width, height, runGen, signal) => {
      if (curCfg.available && curCfg.available.mirage === false) {
        setBadge(cactusBadge, 'unavailable', 'neutral');
        setMeter(cactusMeter, 0, 'Set GOFASTR_CACTUS_RUNTIME_DIR and GOFASTR_CACTUS_MODEL_DIR');
        if (cactusOut) cactusOut.textContent = 'Unavailable: Cactus runtime or mirage.cact not mounted.';
        return;
      }
      setBadge(cactusBadge, 'loading', 'info');
      setMeter(cactusMeter, null, 'Loading Cactus WASM…');
      try {
        const res = await NS.compute.task(curCfg.cactusWorker, 'describe', {
          rgb: rgb.buffer,
          width,
          height,
          modelFile: curCfg.cactusModel,
          language: 'en',
          config: curCfg.cactusConfig,
        }, {
          signal,
          transfer: [rgb.buffer],
          onProgress: (ev) => {
            if (!ev || runGen !== imageGen || !active()) return;
            if (ev.status === 'running') {
              setBadge(cactusBadge, 'running', 'warning');
              setMeter(cactusMeter, null, 'Running Cactus Mirage…');
            } else if (typeof ev.progress === 'number') {
              const name = (ev.file || '').split('/').pop() || 'mirage.cact';
              setBadge(cactusBadge, 'loading', 'info');
              setMeter(cactusMeter, ev.progress, 'Loading ' + name + ' · ' + Math.round(ev.progress) + '%');
            }
          },
        });
        if (runGen !== imageGen || !active()) return;
        const parsed = res.parsed || {};
        drawBoxes(canvas, baseImageData, parsed.objects || [], parsed.text || []);
        const objCount = Array.isArray(parsed.objects) ? parsed.objects.length : 0;
        const ocrCount = Array.isArray(parsed.text) ? parsed.text.length : 0;
        const summary = {
          scene: parsed.scene,
          text: parsed.text,
          objects: (parsed.objects || []).map(({ mask, ...rest }) => rest),
          reasoning: parsed.reasoning,
        };
        setBadge(cactusBadge, res.ms + ' ms', 'success');
        setMeter(cactusMeter, 100, objCount + ' objects' + (ocrCount ? ' · ' + ocrCount + ' OCR' : ''));
        if (cactusOut) cactusOut.textContent = JSON.stringify(summary, null, 2);
      } catch (err) {
        if (runGen !== imageGen || !active() || isAbortErr(err)) return;
        setBadge(cactusBadge, 'error', 'danger');
        setMeter(cactusMeter, 0, String((err && err.message) || err));
        if (cactusOut) cactusOut.textContent = 'Error: ' + String((err && err.message) || err);
      }
    };

    let visionRunSeq = 0;
    runBothBtn.addEventListener('click', async () => {
      cancelVision();
      const mySeq = ++visionRunSeq;
      const runGen = imageGen;
      const ctrl = new AbortController();
      visionAbort = ctrl;
      runBothBtn.disabled = true;
      try {
        await imageReady;
        if (runGen !== imageGen || ctrl.signal.aborted || !active()) return;
        await NS.loadModule('compute');
        if (runGen !== imageGen || ctrl.signal.aborted || !active()) return;
        const curCfg = readConfig();
        const { rgba, rgb, width, height } = extractPixels();
        await Promise.all([
          runOnnx(curCfg, rgba, width, height, runGen, ctrl.signal),
          runCactus(curCfg, rgb, width, height, runGen, ctrl.signal),
        ]);
      } catch (err) {
        if (runGen === imageGen && !ctrl.signal.aborted && active()) {
          const msg = String((err && err.message) || err);
          const av = (readConfig().available) || {};
          if (av.onnx !== false) {
            setBadge(onnxBadge, 'error', 'danger');
            setMeter(onnxMeter, 0, msg);
            if (onnxOut) onnxOut.textContent = 'Error: ' + msg;
          }
          if (av.mirage !== false) {
            setBadge(cactusBadge, 'error', 'danger');
            setMeter(cactusMeter, 0, msg);
            if (cactusOut) cactusOut.textContent = 'Error: ' + msg;
          }
        }
      } finally {
        if (visionAbort === ctrl) visionAbort = null;
        if (mySeq === visionRunSeq && active()) {
          const av = (readConfig().available) || {};
          runBothBtn.disabled = av.onnx === false && av.mirage === false;
        }
      }
    });

    // Cactus Needle 3 tool-calling panel.
    const needlePrompt = root.querySelector('#needle-prompt');
    const needleRunBtn = root.querySelector('#needle-run');
    const needleBadge = root.querySelector('#needle-state');
    const needleMeter = root.querySelector('#needle-meter');
    const needleOut = root.querySelector('#needle-output code') || root.querySelector('#needle-output pre');
    const needleTools = [
      {
        name: 'get_weather',
        description: 'Get current weather for a city',
        parameters: { type: 'object', properties: { city: { type: 'string' } }, required: ['city'] },
      },
      {
        name: 'set_timer',
        description: 'Set a countdown timer',
        parameters: { type: 'object', properties: { minutes: { type: 'integer' }, label: { type: 'string' } }, required: ['minutes'] },
      },
      {
        name: 'create_event',
        description: 'Schedule a calendar event',
        parameters: { type: 'object', properties: { title: { type: 'string' }, time: { type: 'string' }, attendees: { type: 'string' } }, required: ['title', 'time'] },
      },
      {
        name: 'send_email',
        description: 'Send a short email message',
        parameters: { type: 'object', properties: { to: { type: 'string' }, subject: { type: 'string' }, body: { type: 'string' } }, required: ['to', 'body'] },
      },
      {
        name: 'set_lights',
        description: 'Control smart lights in a room',
        parameters: { type: 'object', properties: { room: { type: 'string' }, state: { type: 'string', enum: ['on', 'off'] }, brightness: { type: 'integer' } }, required: ['room', 'state'] },
      },
    ];
    const needlePresets = {
      weather: 'Check the weather in Tokyo and set a 5 minute pasta timer.',
      calendar: 'Schedule a design sync at 3pm with Maya and email Alex that the deck is ready.',
      home: 'Turn on the living room lights to 40 percent and turn off the kitchen lights.',
    };
    for (const [key, text] of Object.entries(needlePresets)) {
      const pbtn = root.querySelector('#needle-preset-' + key);
      if (pbtn && needlePrompt) {
        pbtn.addEventListener('click', () => {
          needlePrompt.value = text;
          needlePrompt.dispatchEvent(new Event('input', { bubbles: true }));
        });
      }
    }
    if (needleRunBtn && needlePrompt) {
      let needleRunSeq = 0;
      needleRunBtn.addEventListener('click', async () => {
        const prompt = (needlePrompt.value || '').trim();
        if (!prompt) return;
        const curCfg = readConfig();
        if (curCfg.available && curCfg.available.needle === false) {
          setBadge(needleBadge, 'unavailable', 'neutral');
          setMeter(needleMeter, 0, 'Set GOFASTR_CACTUS_RUNTIME_DIR and GOFASTR_CACTUS_MODEL_DIR');
          if (needleOut) needleOut.textContent = 'Unavailable: Cactus runtime or needle3.cact not mounted.';
          return;
        }
        if (needleAbort) needleAbort.abort();
        const mySeq = ++needleRunSeq;
        const ctrl = new AbortController();
        needleAbort = ctrl;
        needleRunBtn.disabled = true;
        setBadge(needleBadge, 'loading', 'info');
        setMeter(needleMeter, null, 'Loading Needle 3…');
        try {
          await NS.loadModule('compute');
          if (ctrl.signal.aborted || !active()) return;
          const res = await NS.compute.task(curCfg.cactusWorker, 'complete', {
            prompt,
            tools: needleTools,
            modelFile: curCfg.needleModel || 'needle3.cact',
            config: curCfg.cactusConfig,
          }, {
            signal: ctrl.signal,
            onProgress: (ev) => {
              if (!ev || ctrl.signal.aborted || !active()) return;
              if (ev.status === 'running') {
                setBadge(needleBadge, 'running', 'warning');
                setMeter(needleMeter, null, 'Running Needle 3…');
              } else if (typeof ev.progress === 'number') {
                const name = (ev.file || '').split('/').pop() || 'needle3.cact';
                setBadge(needleBadge, 'loading', 'info');
                setMeter(needleMeter, ev.progress, 'Loading ' + name + ' · ' + Math.round(ev.progress) + '%');
              }
            },
          });
          if (ctrl.signal.aborted || !active()) return;
          const p = res.parsed || {};
          const calls = Array.isArray(p.function_calls) ? p.function_calls : [];
          const tps = typeof p.decode_tps === 'number' && p.decode_tps > 0 ? ' · ' + Math.round(p.decode_tps) + ' tok/s' : '';
          setBadge(needleBadge, res.ms + ' ms' + tps, 'success');
          setMeter(needleMeter, 100, calls.length + ' tool call' + (calls.length === 1 ? '' : 's'));
          if (needleOut) {
            needleOut.textContent = JSON.stringify({
              function_calls: calls,
              confidence: p.confidence,
              decode_tps: p.decode_tps,
              reasoning: p.reasoning,
            }, null, 2);
          }
        } catch (err) {
          if (ctrl.signal.aborted || !active() || isAbortErr(err)) return;
          setBadge(needleBadge, 'error', 'danger');
          setMeter(needleMeter, 0, String((err && err.message) || err));
          if (needleOut) needleOut.textContent = 'Error: ' + String((err && err.message) || err);
        } finally {
          if (needleAbort === ctrl) needleAbort = null;
          if (mySeq === needleRunSeq && active()) {
            const av = (readConfig().available) || {};
            needleRunBtn.disabled = av.needle === false;
          }
        }
      });
    }
  };

  const scan = (root) => {
    const sc = root && root.querySelectorAll ? root : document;
    if (sc.matches && sc.matches('[data-example-local-ai]')) wire(sc);
    sc.querySelectorAll('[data-example-local-ai]').forEach(wire);
  };

  (NS._moduleScanners = NS._moduleScanners || {})['example-local-ai'] = scan;
  scan(document);
})();
