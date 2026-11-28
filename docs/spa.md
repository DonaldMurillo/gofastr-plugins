# Mount a Node SPA in GoFastr

Use `spa.New` to mount a frontend at the same URL in development and
production. The SPA extension in `gofastr.settings.yml` lets `gofastr dev`
start the frontend server alongside the GoFastr app. `gofastr build` builds
the frontend, then compiles the Go app. The production binary serves the
built files directly.

```go
import (
    "os"

    "github.com/DonaldMurillo/gofastr-plugins/spa"
)

app.RegisterPlugin(spa.New("/app", os.DirFS("frontend/dist")))
```

Add this entry to the app's `gofastr.settings.yml`. `frontendDir` is
relative to the settings file. The Go toolchain runs the extension from
the plugin module your app already imports.

```yaml
version: 1
plugins:
  - name: spa
    go_package: github.com/DonaldMurillo/gofastr-plugins/spa/cmd/extension
    hooks: ["pre:build"]
    overrides: [dev]
    config:
      frontendDir: frontend
      devURL: "http://127.0.0.1:5173"
```

From the directory where your Go app runs, use a GoFastr CLI with
`go_package` project plugin support. Trust the SPA extension once, then
run the built-in commands.

```sh
gofastr plugin trust spa --allow-override dev --allow-hook pre:build
gofastr dev
gofastr build
```

The trust command builds the Go plugin from the app's module dependency and
caches it under `.gofastr/plugins/`. Ignore that directory and rerun trust
after upgrading the plugin. GoFastr applies its CLI plugin environment filter
to the dev wrapper. Put development secrets such as `DATABASE_URL` in the
Go app's local `.env` file.

The CLI runs `npm run dev` in `frontend` and passes `GOFASTR_NODE_DEV_URL`
to both processes. Match the Vite `server.host` and `server.port` to that URL
and enable `server.strictPort`. The demo reads those values from the
environment. Keep the package lockfile in `frontend` so the CLI can install
dependencies on a fresh checkout and refresh them when the lockfile changes.
The install includes build tools even when `NODE_ENV=production`. The
examples keep `backend/` and `frontend/` as siblings so Vite handles
frontend edits while GoFastr watches the backend.
The optional `devScript` and `buildScript` fields override the npm script
names `dev` and `build`.

Set your frontend's asset base and client router base to `/app/`. For Vite,
set `base: "/app/"` in `vite.config.js`. Configure your client router with
that same base, for example `createWebHistory(import.meta.env.BASE_URL)` in
Vue Router or `<BrowserRouter basename="/app">` in React Router.

- **Static build.** The build filesystem must have `index.html` at its
  root. Client routes such as
  `/app/projects/42` fall back to that file. Missing JS, CSS, and other common
  assets return HTTP 404. Shell fallback applies to page navigations. You
  can also pass an embedded build using `fs.Sub`.
  GoFastr serves the output directly, so production needs no Node process in this mode.
- **Proxy.** The proxy preserves the public path and query string and forwards
  WebSocket upgrades for Vite hot updates. The upstream serves the same
  prefix as GoFastr. Absolute redirects back to the upstream use the public
  origin. Use `spa.Proxy` directly for a separately managed Node
  server or `spa.Static` to always serve built files.
- Use `/` for a root mount or `""` for the default `/__gofastr/plugin/spa/`.
  GoFastr routes, including its API namespace and method handling, retain
  priority even at the root.

## Call GoFastr from the SPA

Register regular HTTP routes on the GoFastr app, or use entity CRUD with
`framework.WithAPIPrefix("/api")`. In the browser, fetch the GoFastr endpoint
by its origin-relative URL in both modes.

```js
const response = await fetch("/api/counter", { method: "POST" });
if (!response.ok) throw new Error(`HTTP ${response.status}`);
const { count } = await response.json();
```

Mount frontend code and Node upstreams you trust. They share the GoFastr
origin. Apply the host app's normal authentication, authorization, and CSRF
checks to its API routes. GoFastr middleware still wraps SPA requests. If
your frontend needs a custom Content Security Policy, configure it on the
GoFastr app.

## Run a framework example

Use Node 24.15 or newer in the Node 24 LTS line to run the full set. The
examples share a GoFastr counter API and mount their client routes at `/app/`.

| Example directory | Client routing and build |
| --- | --- |
| [`spa/example`](../spa/example) | Vanilla JavaScript, History API, and Vite |
| [`spa/example/react`](../spa/example/react) | React Router, lazy route chunks, and Vite Fast Refresh |
| [`spa/example/vue`](../spa/example/vue) | Vue Router history mode, lazy single-file components, and Vite |
| [`spa/example/svelte`](../spa/example/svelte) | Svelte 5 Router with a base path and Vite |
| [`spa/example/solid`](../spa/example/solid) | Solid Router with a base path and Vite |
| [`spa/example/preact`](../spa/example/preact) | Preact ISO with base-prefixed routes and Vite |
| [`spa/example/lit`](../spa/example/lit) | Lit Router and Vite |
| [`spa/example/qwik`](../spa/example/qwik) | Qwik client-side rendering, History API, and Vite 7 |
| [`spa/example/angular`](../spa/example/angular) | Angular Router, `ng serve`, and `ng build` |

Run the same commands from any row. For example, to start React:

```sh
cd spa/example/react/backend
gofastr plugin trust spa --allow-override dev --allow-hook pre:build
gofastr dev
```

Open `http://localhost:8080/app/`, click **Increment**, then visit **About**
and reload the page to try a client route directly.

React loads its Fast Refresh preamble as an external module, and Qwik loads
its event dispatcher through a Trusted Types policy for the loader URL. Angular supplies `APP_BASE_HREF` to the router and sets
`/app/` as its asset and dev-server base. Vue, Svelte, Lit, and Angular allow
their runtime's named Trusted Types policy. The Solid demo disables Trusted
Types enforcement for its own server because Solid assigns its compiled
templates as strings.

From the same `backend/` directory, run `gofastr build`
to produce `backend/bin/server` and `frontend/dist`. Start that build with
`./bin/server`.

## Verify the examples

With the repository's Playwright dependencies and Chromium available, run
the framework checks from the root of this repository.

```sh
npm --prefix e2e run test:spa
npm --prefix e2e run test:spa -- react angular
```

The checks run `gofastr dev` and `gofastr build` in temporary copies.
They exercise direct links, client navigation, browser history, same-origin
API reads and writes, development updates through the proxy, and 404s for
missing production assets.

The Chromium matrix also runs in CI with a GoFastr CLI built from the upstream
source revision recorded in the workflow. The Qwik production build runs its
TypeScript check before Vite.
