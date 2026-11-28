import { defineConfig } from "vite";
import { svelte } from "@sveltejs/vite-plugin-svelte";
import spa from "../../vite-shared.mjs";

export default defineConfig({ ...spa, plugins: [svelte()] });
