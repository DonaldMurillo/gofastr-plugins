import "@vitejs/plugin-react/preamble";
import { lazy, Suspense, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter, NavLink, Route, Routes } from "react-router";

const About = lazy(() => import("./About.jsx"));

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
    } catch (error) {
      setError(`Could not update the counter. ${error.message}`);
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

createRoot(document.querySelector("#app")).render(
  <BrowserRouter basename={import.meta.env.BASE_URL}>
    <main>
      <nav aria-label="Demo"><NavLink to="/" end>Counter</NavLink><NavLink to="/about">About</NavLink></nav>
      <Suspense fallback={<p role="status">Loading…</p>}>
        <Routes><Route index element={<Counter />} /><Route path="about" element={<About />} /></Routes>
      </Suspense>
    </main>
  </BrowserRouter>,
);
