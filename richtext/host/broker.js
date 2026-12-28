/*!
 * richtext/host/broker.js — host-side ADAPTER for the GoFastr Rich Text plugin.
 *
 * This is now a THIN adapter over the generic platform broker
 * (pluginhost/host/pluginhost.js), which owns the protocol-level machinery:
 * the sandboxed-iframe creation, the versioned postMessage envelope + source
 * check, the ready→init handshake, theme bridging, resize/focus/metric/bootError
 * handling, and SPA teardown. See protocol-v1.md §3/§4/§6 — the protocol is
 * frozen and lives entirely in the generic broker now.
 *
 * This adapter only:
 *   1. registers the richtext manifest (entry URL, sandbox policy, capabilities,
 *      schema) so the generic broker can build the iframe;
 *   2. handles the richtext-SPECIFIC events the generic broker forwards:
 *        - docChanged    → mirror the doc + markdown into the host form's hidden
 *          inputs (so a normal form POST round-trips the canonical blob);
 *        - save          → POST {doc, markdown} to the plugin save RPC;
 *        - requestUpload → POST the image bytes to the plugin upload RPC and
 *          reply uploadResult back to the frame;
 *   3. MIRRORS the generic hooks onto the plugin-specific names the Phase-0
 *      e2e reads (constraint: keep iframe.__richtextReady / __richtextProbes /
 *      __richtextTheme / __richtextLastMetric alive):
 *        - ready        → __richtextReady + __richtextProbes
 *        - themeApplied → __richtextTheme
 *        - metric       → __richtextLastMetric
 *
 * Load order: the generic platform broker MUST load before this adapter so
 * window.__gofastrPluginHost is defined. Both the demo page and
 * richtext.UIHostOption emit pluginhost.js first, then this script.
 */
(function () {
  'use strict';

  var host = window.__gofastrPluginHost;
  if (!host || typeof host.register !== "function") {
    if (typeof console !== "undefined" && console.error) {
      console.error("[richtext] pluginhost broker not loaded before adapter; mount aborted");
    }
    return;
  }

  // Route constants (mirror the Go plugin consts exactly — protocol-v1.md §2/§10).
  // assets.go serves this file with the content-hashed address of the frame.
  var EDITOR_HTML_URL = "/__gofastr/plugin/richtext/editor.html";
  var SAVE_URL        = "/__gofastr/plugin/richtext/save";
  var UPLOAD_URL      = "/__gofastr/plugin/richtext/upload";
  var SCHEMA_VERSION  = "richtext-v1";

  var DEFAULT_CAPS = ["document:read", "document:write", "upload:images", "theme:read"];

  // --- Plugin-specific helpers ---------------------------------------------
  // Each takes the per-iframe `api` object the generic broker hands to onEvent
  // ({iframe, marker, form, csrfToken, sendEvent, request}).

  function parseFor(marker) {
    var raw = marker.getAttribute("data-fui-plugin-for") || "";
    var parts = raw.split(",");
    return { json: (parts[0] || "").trim(), md: (parts[1] || "").trim() };
  }

  function cssEscape(s) {
    if (window.CSS && typeof window.CSS.escape === "function") return window.CSS.escape(s);
    return String(s).replace(/["\\\]]/g, "\\$&");
  }

  function findHiddenInput(form, name) {
    if (!form || !name) return null;
    // form.elements[name] avoids building an attribute selector (injection-safe).
    var el = form.elements ? form.elements[name] : null;
    if (el) {
      if (el.nodeType) return el;          // single element
      if (el.length) return el[0];         // RadioNodeList — take first
    }
    return form.querySelector('input[name="' + cssEscape(name) + '"]');
  }

  // --- An article field (Plugin.Field in Go) --------------------------------
  // The form is what saves: the frame only fills the field's hidden input.

  // The api of each frame that may hold changes not sent yet: its message about
  // the last keystroke can arrive after the submit, so one with focus counts.
  var pending = new Set();
  var focused = new Set();
  var asking = new WeakSet(); // forms waiting for theirs
  var answered = new WeakSet(); // forms being submitted with it

  function forget(api) {
    pending["delete"](api);
    focused["delete"](api);
  }

  function isArticle(api) {
    return api.marker.hasAttribute("data-richtext-label");
  }

  function showNote(api, name, on) {
    var note = api.marker.parentNode && api.marker.parentNode.querySelector('[data-richtext-note="' + name + '"]');
    if (note) note.hidden = !on;
  }

  function writeArticle(api, doc) {
    pending["delete"](api);
    writeHiddenFields(api, doc);
    var input = findHiddenInput(api.form, parseFor(api.marker).json);
    if (input) input.dispatchEvent(new Event("input", { bubbles: true }));
  }

  function setUpArticle(api) {
    var id = api.marker.id;
    var describedBy = api.marker.getAttribute("data-richtext-describedby");
    api.iframe.title = api.marker.getAttribute("data-richtext-label");
    if (describedBy) api.iframe.setAttribute("aria-describedby", describedBy);
    var label = id && api.form && api.form.querySelector('label[for="' + cssEscape(id) + '"]');
    if (label) label.addEventListener("click", function () {
      api.iframe.focus();
      api.sendEvent("focus", {});
    });
  }

  // A form sent within a moment of the last keystroke waits for the editor's
  // latest document. On the window, before any other submit handler.
  window.addEventListener("submit", function (event) {
    var form = event.target;
    if (answered.has(form)) return;
    var late = Array.from(new Set(Array.from(pending).concat(Array.from(focused)))).filter(function (api) {
      if (!api.marker.isConnected) forget(api);
      return api.form === form && api.marker.isConnected;
    });
    if (!late.length) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    if (asking.has(form)) return;
    asking.add(form);
    var submitter = event.submitter;
    Promise.allSettled(late.map(function (api) {
      return api.request("requestSave").then(function (result) {
        showNote(api, "not-sent", false);
        writeArticle(api, result.doc);
      })["catch"](function (err) {
        showNote(api, "not-sent", true);
        throw err;
      });
    })).then(function (results) {
      asking["delete"](form);
      if (results.some(function (r) { return r.status === "rejected"; })) return;
      answered.add(form);
      try {
        form.requestSubmit(submitter && submitter.form === form && !submitter.disabled ? submitter : undefined);
      } finally {
        answered["delete"](form);
      }
    });
  }, true);

  // Mod-S in the frame does what the form's own submit button does.
  function submitForm(form) {
    var button = form && Array.from(form.elements).find(function (el) { return el.type === "submit"; });
    if (button && !button.disabled) form.requestSubmit(button);
  }

  function writeHiddenFields(api, doc, markdown) {
    var form = api.form;
    if (!form) return;
    var fields = parseFor(api.marker);
    var jsonInput = findHiddenInput(form, fields.json);
    var mdInput = findHiddenInput(form, fields.md);
    if (jsonInput) jsonInput.value = doc != null ? JSON.stringify(doc) : "";
    if (mdInput) mdInput.value = markdown != null ? String(markdown) : "";
  }

  function doSave(api, params) {
    var docId = api.marker.getAttribute("data-fui-plugin-docid") || "demo";
    var body = {
      docId: docId,
      doc: params.doc,
      markdown: params.markdown,
      schemaVersion: SCHEMA_VERSION
    };
    var headers = { "Content-Type": "application/json" };
    var tok = api.csrfToken();
    if (tok) headers["X-CSRF-Token"] = tok;
    fetch(SAVE_URL, {
      method: "POST",
      credentials: "same-origin",
      headers: headers,
      body: JSON.stringify(body)
    }).then(function (resp) {
      if (resp.ok) {
        api.sendEvent("saveResult", { ok: true, status: resp.status });
        return;
      }
      // fetch does NOT reject on 4xx/5xx, so a 409 conflict (or 403/500) used to
      // resolve here and be dropped on the floor — a silent lost save. Read the
      // {error} code the handler returns and hand the frame a failed saveResult
      // so it can keep the doc dirty and tell the user (esp. status 409).
      return resp.json().then(
        function (data) { return (data && data.error) || "E_SAVE"; },
        function () { return "E_SAVE"; }
      ).then(function (code) {
        api.sendEvent("saveResult", { ok: false, status: resp.status, code: code });
      });
    })["catch"](function () {
      // Network-level failure (offline, aborted, blocked): also a save that did
      // not land — surface it as status 0 rather than swallowing it.
      api.sendEvent("saveResult", { ok: false, status: 0, code: "E_NETWORK" });
    });
  }

  function doUpload(api, params) {
    var headers = {};
    if (params.name) headers["X-Upload-Name"] = params.name;
    if (params.type) {
      headers["X-Upload-Type"] = params.type;
      headers["Content-Type"] = params.type;
    }
    var tok = api.csrfToken();
    if (tok) headers["X-CSRF-Token"] = tok;
    var body = params.bytes; // ArrayBuffer (structured clone) per §4
    fetch(UPLOAD_URL, {
      method: "POST",
      credentials: "same-origin",
      headers: headers,
      body: body
    }).then(function (resp) { return resp.json(); }).then(function (data) {
      var p = data && data.url
        ? { reqId: params.reqId, url: data.url }
        : { reqId: params.reqId, error: (data && data.error) || "E_UPLOAD" };
      api.sendEvent("uploadResult", p);
    })["catch"](function (err) {
      api.sendEvent("uploadResult", {
        reqId: params.reqId,
        error: (err && err.message) ? err.message : "E_UPLOAD"
      });
    });
  }

  // --- Register with the generic platform broker ---------------------------

  host.register("richtext", {
    manifest: {
      entry:        EDITOR_HTML_URL,
      cached:       /\.[0-9a-f]+\.html$/.test(EDITOR_HTML_URL),
      isolation:    "sandbox-iframe-opaque",
      sandbox:      ["allow-scripts"],
      capabilities: DEFAULT_CAPS,
      minHeight:    "240px",
      schema:       SCHEMA_VERSION,
      title:        "Rich Text editor"
    },
    config: {},
    onEvent: function (method, params, api) {
      params = params || {};
      var frame = api.iframe;
      switch (method) {
        case "ready":
          // Mirror the handshake signal + isolation probes the e2e reads.
          frame.__richtextReady = true;
          frame.__richtextProbes = params.probes || null;
          if (isArticle(api)) setUpArticle(api);
          break;
        case "themeApplied":
          frame.__richtextTheme = params; // {scheme, sample:{--name:value}}
          break;
        case "metric":
          frame.__richtextLastMetric = params; // {p50, p99, count, …}
          break;
        case "docPending":
          pending.add(api);
          break;
        case "focusChanged":
          if (isArticle(api)) focused[params.focused ? "add" : "delete"](api);
          break;
        case "submit":
          if (isArticle(api)) submitForm(api.form);
          break;
        case "docChanged":
          if (isArticle(api)) writeArticle(api, params.doc);
          else writeHiddenFields(api, params.doc, params.markdown);
          break;
        case "bootError":
          // The generic broker shows the article itself; the input still holds
          // it, so saving the form changes nothing.
          forget(api);
          showNote(api, "cannot-open", true);
          break;
        case "save":
          doSave(api, params);
          break;
        case "requestUpload":
          doUpload(api, params);
          break;
        default:
          // resize / themeChanged are handled by the
          // generic broker; nothing richtext-specific to do.
          break;
      }
    }
  });
})();
