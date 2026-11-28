const counter = document.querySelector("#counter");
const about = document.querySelector("#about");
const button = counter.querySelector("button");
const output = counter.querySelector("output");
const status = document.querySelector("#status");
const routes = document.querySelectorAll("[data-route]");

function renderRoute() {
  const showingAbout = location.pathname === `${import.meta.env.BASE_URL}about`;
  about.hidden = !showingAbout;
  counter.hidden = showingAbout;
  for (const link of routes) {
    if (link.pathname === location.pathname) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
}

for (const link of routes) {
  link.addEventListener("click", (event) => {
    if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button !== 0) return;
    event.preventDefault();
    history.pushState(null, "", link.href);
    renderRoute();
  });
}
window.addEventListener("popstate", renderRoute);
renderRoute();

async function updateCounter(method) {
  button.disabled = true;
  status.textContent = "";
  try {
    const response = await fetch("/api/counter", { method });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const { count } = await response.json();
    output.textContent = count;
  } catch (error) {
    status.textContent = `Could not update the counter. ${error.message}`;
  } finally {
    button.disabled = false;
  }
}

button.addEventListener("click", () => updateCounter("POST"));
updateCounter("GET");
