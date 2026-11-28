<script setup>
import { onMounted, ref } from "vue";

const count = ref("…");
const busy = ref(true);
const error = ref("");

async function update(method) {
  busy.value = true;
  error.value = "";
  try {
    const response = await fetch("/api/counter", { method });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    count.value = (await response.json()).count;
  } catch (err) {
    error.value = `Could not update the counter. ${err.message}`;
  } finally {
    busy.value = false;
  }
}

onMounted(() => update("GET"));
</script>

<template>
  <section>
    <h1>GoFastr counter</h1>
    <p>Current count <output aria-live="polite">{{ count }}</output></p>
    <button type="button" :disabled="busy" @click="update('POST')">Increment</button>
    <p role="status">{{ error }}</p>
  </section>
</template>
