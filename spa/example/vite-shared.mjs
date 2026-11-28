const devURL = new URL(process.env.GOFASTR_NODE_DEV_URL ?? "http://127.0.0.1:5173");

export default {
  base: "/app/",
  server: {
    host: devURL.hostname.replace(/^\[|\]$/g, ""),
    port: Number(devURL.port || 80),
    strictPort: true,
  },
};
