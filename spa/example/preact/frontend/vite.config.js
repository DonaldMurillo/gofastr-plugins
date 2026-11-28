import { defineConfig } from "vite";
import preact from "@preact/preset-vite";
import spa from "../../vite-shared.mjs";

export default defineConfig({ ...spa, plugins: [preact()] });
