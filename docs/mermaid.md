# Mermaid diagram plugin (`mermaid`)

An isolated Mermaid diagram editor/renderer — the **second** heavy-JS plugin and
the **completeness canary**: it exists to prove the extracted
[`pluginhost`](plugin-platform.md) platform generalizes beyond the editor, rather
than being shaped around it.

- **Identity:** `Name = "mermaid"`, `Version = "0.1.0-phase0"`,
  `RoutePrefix = "/__gofastr/plugin/mermaid"`, `SchemaVersion = "mermaid-v1"`.
- **Module path:** `github.com/DonaldMurillo/gofastr-plugins/mermaid`.

## What it is

A Mermaid source editor that renders diagrams inside the same opaque-origin
sandboxed iframe as the Rich Text editor (`sandbox="allow-scripts"` without
`allow-same-origin`), reusing every platform piece: `pluginhost.AssetServer`,
`pluginhost.Allow`, `pluginhost.MountMarker`, `pluginhost.RegisterBrokerRoute`,
and the generic broker. The only plugin-specific code is the Go wiring
(`New` / `Init` / `Mount` / `handleSave`), the thin JS adapter
(`host/adapter.js`) that registers with the generic broker, and the framed
client assets (`assets/diagram.{html,js,css}`).

## Document model

- **Canonical** = `{ "source": "<mermaid text>" }`, `schemaVersion = "mermaid-v1"`.
- A single hidden input (`diagram_source`) is synced on `docChanged`, so a form
  POST round-trips the source text.
- There is **no upload path** — mermaid has no `upload:images` capability.

## Capabilities used

`DefaultCapabilities`: `document:read`, `document:write`, `theme:read`. The
`POST /save` route gates on `document:write` via `pluginhost.Allow` →
`auth.HasScope`. See [`plugin-platform.md`](plugin-platform.md#the-capability-model).

## How to mount it

```go
import "github.com/DonaldMurillo/gofastr-plugins/mermaid"

app.RegisterPlugin(mermaid.New(
    mermaid.WithDemoPage(),   // serve the self-contained demo at "/mermaid"
    // mermaid.WithDevGrantAll(),            // Phase-0 demo only — bypasses auth.HasScope
    // mermaid.WithCapabilities(...),        // override the grant set
    // mermaid.WithSaveHandler(fn),          // default: in-memory map keyed by DocID
))
```

`New` builds and `Validate()`s a `pluginhost.Manifest` so a bad isolation/sandbox
config aborts construction rather than silently de-opaquing the frame at runtime.
`Init` registers the broker route, the framed diagram assets, the adapter, and
the `POST /save` route. Drop the mount marker into a form:

```go
mermaid.Mount(mermaid.MountConfig{
    DocID:       "demo",            // persistence key
    SourceField: "diagram_source",  // hidden input for the mermaid text
    MinHeight:   "320px",           // initial iframe height before first resize
    Doc:         initialDoc,        // optional initial {source:"..."} JSON
})
```

Apps rendering through a `UIHost` inject the host scripts with
`mermaid.UIHostOption()` — platform broker first, then this plugin's adapter:

```go
uihost.New(..., mermaid.UIHostOption())
```

## Co-mounting with the editor

The mermaid demo lives at `/mermaid` (not `/`, which the richtext demo owns), so
both plugins co-mount in the same app — which is exactly what the
[`example`](../example/main.go) app does. That an unrelated second plugin mounts
cleanly on the shared platform is the canary: a plugin that cannot mount here is
a platform gap, not a plugin bug.

## Bundled Mermaid version, defaults, and size

The plugin bundles **Mermaid 12.4.1** (upgraded from 11.16.1 so transitive
`katex` moves to `0.18.10`, along with `dompurify` `3.5.3` and `es-toolkit`
`1.54.0`; building requires Node `>=22.12.0` and the runtime targets ES2024 /
Safari 17.4+).

- **Defaults (`classic` look, `dagre` layout):** Mermaid 12 changed its own
  defaults to `look: "neo"` and `layout: "elk"`. `mermaid/js/src/diagram.ts`
  explicitly initializes Mermaid with `look: "classic"` and `layout: "dagre"` so
  existing diagrams keep their v11 flat borders and dagre layout. A diagram can
  still opt into `neo` or `elk` per diagram with YAML front matter
  (`---\nconfig:\n  look: neo\n  layout: elk\n---`) or a `%%{init: ...}%%`
  directive.
- **Remaining visual differences from v11:** Sequence and state diagrams keep
  the same geometry and styling. Flowcharts pick up Mermaid 12's new
  `wrappingWidth: 120` and `minNodeWidth: 120` defaults (longer labels wrap
  earlier and short boxes are slightly wider), and KaTeX `0.18.10` falls back to
  the browser's math font before Times New Roman.
- **Bundle size (`mermaid/assets/diagram.js`):** Grew from **3.46 MB raw /
  961 KB gzip** (`3,459,472` / `961,413` B) on 11.16.1 to **5.57 MB raw /
  1.61 MB gzip** (`5,565,444` / `1,610,888` B) on 12.4.1 because Mermaid 12
  bundles `elkjs` directly inside its published npm entry point (`mermaid.core.mjs`).
  There is no supported npm build option or entry point to omit ELK without
  losing features (`@mermaid-js/tiny` drops KaTeX, mindmap, and architecture
  diagrams and is CDN-only), so ELK stays bundled rather than patching Mermaid's
  internals.
