import { render } from "preact";
import { useEffect, useState } from "preact/hooks";
import { LocationProvider, Route, Router, useLocation } from "preact-iso";

const base = import.meta.env.BASE_URL;

function Counter() {
  const [count, setCount] = useState("…");
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");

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

  useEffect(() => { update("GET"); }, []);

  return <section>
    <h1>GoFastr counter</h1>
    <p>Current count <output aria-live="polite">{count}</output></p>
    <button type="button" disabled={busy} onClick={() => update("POST")}>Increment</button>
    <p role="status">{error}</p>
  </section>;
}

function About() {
  return <section><h1>About this demo</h1><p>Preact ISO routes pages under the GoFastr mount path.</p></section>;
}

function App() {
  const { path } = useLocation();
  return <main>
    <nav aria-label="Demo">
      <a href={base} aria-current={path === base ? "page" : undefined}>Counter</a>
      <a href={`${base}about`} aria-current={path === `${base}about` ? "page" : undefined}>About</a>
    </nav>
    <Router><Route path={base} component={Counter} /><Route path={`${base}about`} component={About} /></Router>
  </main>;
}

render(<LocationProvider><App /></LocationProvider>, document.querySelector("#app"));
