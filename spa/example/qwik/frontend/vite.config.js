import { defineConfig } from "vite";
import { qwikVite } from "@builder.io/qwik/optimizer";
import spa from "../../vite-shared.mjs";

export default defineConfig({ ...spa, plugins: [qwikVite({ csr: true })] });
