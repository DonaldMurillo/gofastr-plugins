import { createSignal, onMount } from "solid-js";
import { render } from "solid-js/web";
import { A, Route, Router } from "@solidjs/router";
import About from "./About.jsx";

function Counter() {
  const [count, setCount] = createSignal("…");
  const [busy, setBusy] = createSignal(true);
  const [error, setError] = createSignal("");

  async function update(method) {
    setBusy(true);
    setError("");
    try {
      const response = await fetch("/api/counter", { method });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      setCount((await response.json()).count);
    } catch (err) {
      setError(`Could not update the counter. ${err.message}`);
    } finally {
      setBusy(false);
    }
  }

  onMount(() => update("GET"));

  return <section>
    <h1>GoFastr counter</h1>
    <p>Current count <output aria-live="polite">{count()}</output></p>
    <button type="button" disabled={busy()} onClick={() => update("POST")}>Increment</button>
    <p role="status">{error()}</p>
  </section>;
}

function Layout(props) {
  return <main>
    <nav aria-label="Demo"><A href="/" end>Counter</A><A href="/about">About</A></nav>
    {props.children}
  </main>;
}

render(() => (
  <Router base={import.meta.env.BASE_URL.replace(/\/$/, "")} root={Layout}>
    <Route path="/" component={Counter} />
    <Route path="/about" component={About} />
  </Router>
), document.querySelector("#app"));
