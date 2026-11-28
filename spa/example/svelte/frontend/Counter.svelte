<script>
  import { onMount } from "svelte";

  let count = $state("…");
  let busy = $state(true);
  let error = $state("");

  async function update(method) {
    busy = true;
    error = "";
    try {
      const response = await fetch("/api/counter", { method });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      count = (await response.json()).count;
    } catch (err) {
      error = `Could not update the counter. ${err.message}`;
    } finally {
      busy = false;
    }
  }

  onMount(() => { update("GET"); });
</script>

<section>
  <h1>GoFastr counter</h1>
  <p>Current count <output aria-live="polite">{count}</output></p>
  <button type="button" disabled={busy} onclick={() => update("POST")}>Increment</button>
  <p role="status">{error}</p>
</section>
