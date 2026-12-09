declare module "maplibre-gl/dist/maplibre-gl-worker.mjs" {
  // The build imports the standalone worker as source text for a blob URL.
  const source: string;
  export default source;
}
