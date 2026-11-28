import { LitElement, html } from "lit";
import { Router } from "@lit-labs/router";

const base = import.meta.env.BASE_URL;
const about = `${base}about`;

class DemoCounter extends LitElement {
  static properties = { count: { state: true }, busy: { state: true }, error: { state: true } };

  constructor() {
    super();
    this.count = "…";
    this.busy = true;
    this.error = "";
  }

  createRenderRoot() { return this; }

  firstUpdated() { this.updateCounter("GET"); }

  async updateCounter(method) {
    this.busy = true;
    this.error = "";
    try {
      const response = await fetch("/api/counter", { method });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      this.count = (await response.json()).count;
    } catch (err) {
      this.error = `Could not update the counter. ${err.message}`;
    } finally {
      this.busy = false;
    }
  }

  render() {
    return html`<section>
      <h1>GoFastr counter</h1>
      <p>Current count <output aria-live="polite">${this.count}</output></p>
      <button type="button" ?disabled=${this.busy} @click=${() => this.updateCounter("POST")}>Increment</button>
      <p role="status">${this.error}</p>
    </section>`;
  }
}

class DemoApp extends LitElement {
  routes = new Router(this, [
    { path: base, render: () => html`<demo-counter></demo-counter>` },
    { path: about, render: () => html`<section><h1>About this demo</h1><p>Lit renders both routes as web components.</p></section>` },
  ]);

  createRenderRoot() { return this; }

  render() {
    return html`<main>
      <nav aria-label="Demo"><a href=${base}>Counter</a><a href=${about}>About</a></nav>
      ${this.routes.outlet()}
    </main>`;
  }
}

customElements.define("demo-counter", DemoCounter);
customElements.define("demo-app", DemoApp);
document.querySelector("#app").append(document.createElement("demo-app"));
