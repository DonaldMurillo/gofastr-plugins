import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
import spa from "../../vite-shared.mjs";

export default defineConfig({ ...spa, plugins: [vue()] });
