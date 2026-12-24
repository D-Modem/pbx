// serve.mjs serves the single-page GUI for development and for the tests,
// with no build step. The app folder is the root of the site, and
// /static/ comes from the folder of the server pages (../static), as on
// the Pages site.
//
//   node tools/serve.mjs [port]     (default 8098)
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { extname, join, normalize, dirname } from "node:path";
import { fileURLToPath } from "node:url";

const app = join(dirname(fileURLToPath(import.meta.url)), "..");
const types = { ".html": "text/html", ".js": "text/javascript", ".css": "text/css", ".svg": "image/svg+xml", ".png": "image/png", ".json": "application/json" };

// file returns the file of a URL path, or null for a path out of the site.
//   - path: the URL path.
export function file(path) {
  const clean = normalize(decodeURIComponent(path.split("?")[0])).replace(/^(\.\.[/\\])+/, "");
  if (clean.startsWith("/static/")) return join(app, "..", clean);
  return join(app, clean === "/" ? "index.html" : clean);
}

// serve starts the server and returns it.
//   - port: the TCP port; 0 for a free port.
export function serve(port) {
  return createServer(async (req, res) => {
    try {
      const path = file(req.url);
      const body = await readFile(path);
      res.writeHead(200, { "Content-Type": types[extname(path)] || "application/octet-stream" });
      res.end(body);
    } catch {
      res.writeHead(404).end("not found");
    }
  }).listen(port, "127.0.0.1");
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const port = Number(process.argv[2]) || 8098;
  serve(port);
  console.log(`D-PBX GUI on http://127.0.0.1:${port}/`);
}
