// Custom dictation UI demo wired purely to gofastr:dictate events.
(() => {
  'use strict';
  const NS = window.__gofastr = window.__gofastr || {};
  if (NS.loadedModules && NS.loadedModules['speech-demo-custom']) return;
  (NS.loadedModules = NS.loadedModules || {})['speech-demo-custom'] = true;

  const wired = new WeakSet();
  const tones = {
    idle: 'fui-badge--neutral',
    recording: 'fui-badge--danger',
    loading: 'fui-badge--info',
    transcribing: 'fui-badge--warning',
    error: 'fui-badge--danger',
  };
  const allTones = ['fui-badge--neutral', 'fui-badge--danger', 'fui-badge--info', 'fui-badge--warning', 'fui-badge--success'];

  const wire = (root) => {
    if (!root || wired.has(root)) return;
    const field = root.querySelector('#speech-custom');
    const btn = root.querySelector('#speech-custom-trigger');
    const badge = root.querySelector('#speech-custom-state');
    const meterWrap = root.querySelector('#speech-custom-meter');
    const meter = meterWrap ? meterWrap.querySelector('progress') : null;
    const desc = meterWrap ? meterWrap.querySelector('.fui-progress__desc') : null;
    const tsToggle = root.querySelector('#speech-custom-timestamp');
    const logEl = root.querySelector('#speech-custom-log code') || root.querySelector('#speech-custom-log pre');
    if (!field || !btn) return;
    wired.add(root);

    const btnLabel = btn.querySelector('.fui-button__label') || btn;
    const lines = [];
    let lastState = '';
    let lastPctBucket = -1;
    let sawAudio = false;

    const pushLog = (line) => {
      if (!logEl) return;
      const now = new Date().toTimeString().slice(0, 8);
      lines.push('[' + now + '] ' + line);
      if (lines.length > 12) lines.shift();
      logEl.textContent = lines.join('\n');
    };

    const setBadge = (state) => {
      if (!badge) return;
      badge.classList.remove(...allTones);
      badge.classList.add(tones[state] || 'fui-badge--neutral');
      badge.textContent = state;
    };

    const setBtnText = (txt) => {
      if (btnLabel !== btn) btnLabel.textContent = txt;
      else {
        const icon = btn.querySelector('.fui-button__icon, svg');
        btn.textContent = txt;
        if (icon) btn.prepend(icon);
      }
    };

    field.addEventListener('gofastr:dictate', (e) => {
      const d = e.detail || {};
      const state = d.state || 'idle';

      if (state !== lastState) {
        lastState = state;
        lastPctBucket = -1;
        sawAudio = false;
        setBadge(state);
        if (state === 'recording') setBtnText('Stop');
        else if (state === 'loading') setBtnText('Loading…');
        else if (state === 'transcribing') setBtnText('Transcribing…');
        else setBtnText('Record');
        if (!d.text && !d.error && typeof d.level !== 'number' && typeof d.progress !== 'number') {
          pushLog('state → ' + state);
        }
      }

      if (state === 'recording' && typeof d.level === 'number') {
        const pct = Math.round(Math.max(0, Math.min(1, d.level)) * 100);
        if (meter) meter.value = pct;
        if (desc) desc.textContent = pct > 3 ? ('Mic level ' + pct + '%') : 'Listening…';
        if (pct > 3 && !sawAudio) {
          sawAudio = true;
          pushLog('audio detected (level=' + d.level.toFixed(2) + ')');
        }
      } else if (state === 'loading') {
        const file = (d.file || '').split('/').pop() || 'model';
        if (typeof d.progress === 'number' && Number.isFinite(d.progress)) {
          const pct = Math.round(Math.max(0, Math.min(100, d.progress)));
          if (meter) meter.value = pct;
          if (desc) desc.textContent = 'Loading ' + file + ' · ' + pct + '%';
          const bucket = Math.floor(pct / 25);
          if (bucket !== lastPctBucket) {
            lastPctBucket = bucket;
            pushLog('loading ' + file + ' (' + pct + '%)');
          }
        } else {
          if (meter) meter.removeAttribute('value');
          if (desc) desc.textContent = 'Loading ' + file + '…';
        }
      } else if (state === 'transcribing') {
        if (meter) meter.removeAttribute('value');
        if (desc) desc.textContent = 'Running Whisper in worker…';
      } else if (state === 'error') {
        if (meter) meter.value = 0;
        if (desc) desc.textContent = d.error || 'Error';
        pushLog('error: ' + (d.error || 'unknown'));
      } else if (state === 'idle') {
        if (meter) meter.value = 0;
        if (desc) desc.textContent = 'Idle';
        if (d.text) {
          if (tsToggle && tsToggle.checked) {
            e.preventDefault();
            const stamp = '[' + new Date().toTimeString().slice(0, 8) + '] ';
            const sep = field.value && !field.value.endsWith('\n') ? '\n' : '';
            field.value = field.value + sep + stamp + d.text;
            field.dispatchEvent(new Event('input', { bubbles: true }));
            pushLog('intercepted (preventDefault): "' + d.text + '"');
          } else {
            pushLog('inserted: "' + d.text + '"');
          }
        }
      }
    });
  };

  const scan = (root) => {
    const sc = root && root.querySelectorAll ? root : document;
    if (sc.matches && sc.matches('[data-speech-custom-demo]')) wire(sc);
    sc.querySelectorAll('[data-speech-custom-demo]').forEach(wire);
  };

  (NS._moduleScanners = NS._moduleScanners || {})['speech-demo-custom'] = scan;
  scan(document);
})();
