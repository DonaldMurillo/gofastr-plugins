import { $, component$, render, useOnWindow, useSignal, useVisibleTask$ } from "@builder.io/qwik";
import loaderURL from "@builder.io/qwik/qwikloader.js?url&no-inline";

const base = import.meta.env.BASE_URL;
const about = `${base}about`;

const App = component$(() => {
  const path = useSignal(location.pathname);
  const count = useSignal<number | string>("…");
  const busy = useSignal(true);
  const error = useSignal("");

  const update = $(async (method: string) => {
    busy.value = true;
    error.value = "";
    try {
      const response = await fetch("/api/counter", { method });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      count.value = (await response.json()).count;
    } catch (err) {
      error.value = `Could not update the counter. ${err instanceof Error ? err.message : err}`;
    } finally {
      busy.value = false;
    }
  });

  useVisibleTask$(() => update("GET"), { strategy: "document-ready" });
  useOnWindow("popstate", $(() => { path.value = location.pathname; }));

  return <main>
    <nav aria-label="Demo">
      <a href={base} data-route aria-current={path.value === base ? "page" : undefined}>Counter</a>
      <a href={about} data-route aria-current={path.value === about ? "page" : undefined}>About</a>
    </nav>
    {path.value === about ? (
      <section><h1>About this demo</h1><p>Qwik renders this SPA in the browser with History API navigation.</p></section>
    ) : (
      <section>
        <h1>GoFastr counter</h1>
        <p>Current count <output aria-live="polite">{count.value}</output></p>
        <button type="button" disabled={busy.value} onClick$={() => update("POST")}>Increment</button>
        <p role="status">{error.value}</p>
      </section>
    )}
  </main>;
});

const root = document.querySelector<HTMLElement>("#app")!;
root.addEventListener("click", (event) => {
  if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
  const link = (event.target as Element).closest<HTMLAnchorElement>("a[data-route]");
  if (!link) return;
  event.preventDefault();
  history.pushState(null, "", link.href);
  window.dispatchEvent(new PopStateEvent("popstate"));
});

// Keep the named Trusted Types policy for the life of this document so
// re-evaluating this module during Vite hot updates reuses it.
type LoaderPolicy = { createScriptURL(url: string): unknown };
const page = window as Window & {
  qwikLoaderPolicy?: LoaderPolicy;
  trustedTypes?: {
    createPolicy(name: string, rules: { createScriptURL(url: string): string }): LoaderPolicy;
  };
};
const loaderPolicy = page.qwikLoaderPolicy ??= page.trustedTypes?.createPolicy("qwik-loader", {
  createScriptURL(url) {
    if (url !== loaderURL) throw new TypeError("Unexpected Qwik loader URL");
    return url;
  },
});
const loader = document.createElement("script");
loader.src = (loaderPolicy?.createScriptURL(loaderURL) ?? loaderURL) as string;
loader.type = "module";
loader.addEventListener("load", () => render(root, <App />), { once: true });
document.head.append(loader);
