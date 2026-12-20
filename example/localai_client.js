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

  const renderAttribution = (el, sample) => {
    if (!el) return;
    el.textContent = '';
    if (!sample) {
      el.textContent = 'Local upload — processed only in your browser.';
      return;
    }
    const link = (href, text) => {
      const a = document.createElement('a');
      a.href = href;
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
    let imageReady = Promise.resolve();

    const drawImgToCanvas = (img) => {
      const maxSide = 600;
      const scale = Math.min(1, maxSide / Math.max(img.naturalWidth || 1, img.naturalHeight || 1));
      canvas.width = Math.max(1, Math.round(img.naturalWidth * scale));
      canvas.height = Math.max(1, Math.round(img.naturalHeight * scale));
      const ctx = canvas.getContext('2d');
      ctx.drawImage(img, 0, 0, canvas.width, canvas.height);
      baseImageData = ctx.getImageData(0, 0, canvas.width, canvas.height);
    };

    const loadURL = (url, sampleMeta) => {
      renderAttribution(attrEl, sampleMeta);
      imageReady = new Promise((resolve) => {
        const img = new Image();
        img.onload = () => { drawImgToCanvas(img); resolve(); };
        img.onerror = () => resolve();
        img.src = url;
      });
      return imageReady;
    };

    const loadFile = (file) => {
      if (!file) return;
      renderAttribution(attrEl, null);
      const url = URL.createObjectURL(file);
      imageReady = new Promise((resolve) => {
        const img = new Image();
        img.onload = () => { URL.revokeObjectURL(url); drawImgToCanvas(img); resolve(); };
        img.onerror = () => { URL.revokeObjectURL(url); resolve(); };
        img.src = url;
      });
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
      if (!baseImageData) {
        const ctx = canvas.getContext('2d');
        baseImageData = ctx.getImageData(0, 0, canvas.width, canvas.height);
      }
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

    const runOnnx = async (curCfg, rgba, width, height) => {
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
          transfer: [rgba.buffer],
          onProgress: (ev) => {
            if (!ev) return;
            if (ev.status === 'running') {
              setBadge(onnxBadge, 'running', 'warning');
              setMeter(onnxMeter, null, 'Running MobileNetV4…');
            } else if (typeof ev.progress === 'number') {
              const name = (ev.file || 'model').split('/').pop();
              setBadge(onnxBadge, 'loading', 'info');
              setMeter(onnxMeter, ev.progress, 'Loading ' + name + ' · ' + Math.round(ev.progress) + '%');
            }
          },
        });
        const top = (res.labels || []).map((x, i) => (i + 1) + '. ' + x.label + ' (' + (x.score * 100).toFixed(1) + '%)');
        setBadge(onnxBadge, res.ms + ' ms', 'success');
        setMeter(onnxMeter, 100, (res.labels && res.labels[0]) ? res.labels[0].label : 'Done');
        if (onnxOut) onnxOut.textContent = top.length ? top.join('\n') : 'No predictions';
      } catch (err) {
        setBadge(onnxBadge, 'error', 'danger');
        setMeter(onnxMeter, 0, String((err && err.message) || err));
        if (onnxOut) onnxOut.textContent = 'Error: ' + String((err && err.message) || err);
      }
    };

    const runCactus = async (curCfg, rgb, width, height) => {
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
          transfer: [rgb.buffer],
          onProgress: (ev) => {
            if (!ev) return;
            if (ev.status === 'running') {
              setBadge(cactusBadge, 'running', 'warning');
              setMeter(cactusMeter, null, 'Running Cactus Mirage…');
            } else if (typeof ev.progress === 'number') {
              const name = (ev.file || 'mirage.cact').split('/').pop();
              setBadge(cactusBadge, 'loading', 'info');
              setMeter(cactusMeter, ev.progress, 'Loading ' + name + ' · ' + Math.round(ev.progress) + '%');
            }
          },
        });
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
        setBadge(cactusBadge, 'error', 'danger');
        setMeter(cactusMeter, 0, String((err && err.message) || err));
        if (cactusOut) cactusOut.textContent = 'Error: ' + String((err && err.message) || err);
      }
    };

    let busy = false;
    runBothBtn.addEventListener('click', async () => {
      if (busy) return;
      busy = true;
      runBothBtn.disabled = true;
      try {
        await imageReady;
        await NS.loadModule('compute');
        const curCfg = readConfig();
        const { rgba, rgb, width, height } = extractPixels();
        await Promise.all([
          runOnnx(curCfg, rgba, width, height),
          runCactus(curCfg, rgb, width, height),
        ]);
      } finally {
        busy = false;
        runBothBtn.disabled = false;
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
      let needleBusy = false;
      needleRunBtn.addEventListener('click', async () => {
        const prompt = (needlePrompt.value || '').trim();
        if (needleBusy || !prompt) return;
        needleBusy = true;
        needleRunBtn.disabled = true;
        setBadge(needleBadge, 'loading', 'info');
        setMeter(needleMeter, null, 'Loading Needle 3…');
        try {
          await NS.loadModule('compute');
          const curCfg = readConfig();
          const res = await NS.compute.task(curCfg.cactusWorker, 'complete', {
            prompt,
            tools: needleTools,
            modelFile: curCfg.needleModel || 'needle3.cact',
            config: curCfg.cactusConfig,
          }, {
            onProgress: (ev) => {
              if (!ev) return;
              if (ev.status === 'running') {
                setBadge(needleBadge, 'running', 'warning');
                setMeter(needleMeter, null, 'Running Needle 3…');
              } else if (typeof ev.progress === 'number') {
                const name = (ev.file || 'needle3.cact').split('/').pop();
                setBadge(needleBadge, 'loading', 'info');
                setMeter(needleMeter, ev.progress, 'Loading ' + name + ' · ' + Math.round(ev.progress) + '%');
              }
            },
          });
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
          setBadge(needleBadge, 'error', 'danger');
          setMeter(needleMeter, 0, String((err && err.message) || err));
          if (needleOut) needleOut.textContent = 'Error: ' + String((err && err.message) || err);
        } finally {
          needleBusy = false;
          needleRunBtn.disabled = false;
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
