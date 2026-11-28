import { defineConfig } from "vite";
import solid from "vite-plugin-solid";
import spa from "../../vite-shared.mjs";

export default defineConfig({ ...spa, plugins: [solid()] });
