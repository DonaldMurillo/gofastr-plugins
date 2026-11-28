import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import spa from "../../vite-shared.mjs";

// Load Fast Refresh from the entry module so the default GoFastr CSP can
// enforce script-src 'self' in development as well as production.
const plugins = react().map((plugin) => ({ ...plugin, transformIndexHtml: undefined }));

export default defineConfig({ ...spa, plugins });
