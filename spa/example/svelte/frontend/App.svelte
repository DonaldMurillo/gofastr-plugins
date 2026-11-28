<script>
  import { Router, route } from "@mateothegreat/svelte5-router";
  import About from "./About.svelte";
  import Counter from "./Counter.svelte";

  const base = import.meta.env.BASE_URL;
  const routes = [
    { path: "/", component: Counter },
    { path: "/about", component: About },
  ];
</script>

<main>
  <nav aria-label="Demo"><a href={base} use:route>Counter</a><a href={base + "about"} use:route>About</a></nav>
  <Router basePath={base.slice(0, -1)} {routes} />
</main>
