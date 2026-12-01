import { sveltekit } from "@sveltejs/kit/vite";
import tailwindcss from "@tailwindcss/vite";
import { defineConfig } from "vite";
import type { ClientRequest, IncomingMessage } from "node:http";

/**
 * `qt serve` is the only server. Vite proxies the API (REST and the /v1/ws
 * WebSocket) to it so the browser talks to one origin and there is no CORS.
 *
 * The proxy keeps the browser's Host header (no changeOrigin): qt serve
 * checks that a cookie-authenticated WebSocket's Origin matches Host, and
 * browsers send no Sec-Fetch-Site on WebSocket handshakes. Put the same rule
 * in any production reverse proxy (nginx: proxy_set_header Host $host).
 *
 * CUTIE_TOKEN, when set, is injected into the UI's own proxied requests, so local
 * development needs no sign-in (scripts/dev.sh sets it). Without it the UI
 * sends you to /signin and uses the session cookie, as in production.
 */
const apiTarget = process.env.CUTIE_API_PROXY_TARGET ?? "http://127.0.0.1:8080";
const webPort = Number(process.env.WEB_PORT ?? 5180);
const token = process.env.CUTIE_TOKEN;

/**
 * Add the dev token only to requests from the UI itself. Bearer requests skip
 * qt serve's cross-site check, so injecting it everywhere would let any page
 * the developer visits drive the API through localhost.
 */
function inject(out: ClientRequest, req: IncomingMessage) {
  const site = req.headers["sec-fetch-site"];
  const origin = req.headers.origin;
  let same = site === "same-origin";
  if (!site && origin) {
    try {
      same = new URL(origin).host === req.headers.host;
    } catch {
      same = false; // "null" and other opaque origins
    }
  }
  if (same) out.setHeader("Authorization", `Bearer ${token}`);
}

export default defineConfig({
  // The UI build's version (`make web` / the Dockerfile set CUTIE_VERSION to
  // the short git commit); compared with the server's in the UI.
  define: { __CUTIE_VERSION__: JSON.stringify(process.env.CUTIE_VERSION || "dev") },
  plugins: [tailwindcss(), sveltekit()],
  server: {
    host: true,
    port: webPort,
    strictPort: true,
    proxy: {
      "/v1": {
        target: apiTarget,
        ws: true,
        configure(proxy) {
          if (!token) return;
          proxy.on("proxyReq", (out, req) => inject(out, req));
          proxy.on("proxyReqWs", (out, req) => inject(out, req));
        },
      },
    },
  },
});
