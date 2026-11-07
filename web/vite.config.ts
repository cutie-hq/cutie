import { sveltekit } from '@sveltejs/kit/vite';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';

/**
 * `qt serve` is the only server. Vite proxies the API (REST and the /v1/ws
 * WebSocket) to it so the browser talks to one origin and there is no CORS.
 *
 * The proxy keeps the browser's Host header (no changeOrigin): qt serve
 * checks that a cookie-authenticated WebSocket's Origin matches Host, and
 * browsers send no Sec-Fetch-Site on WebSocket handshakes. Put the same rule
 * in any production reverse proxy (nginx: proxy_set_header Host $host).
 *
 * QT_TOKEN, when set, is injected into every proxied request, so local
 * development needs no sign-in (scripts/dev.sh sets it). Without it the UI
 * sends you to /signin and uses the session cookie, as in production.
 */
const apiTarget = process.env.QT_API_PROXY_TARGET ?? 'http://127.0.0.1:8080';
const webPort = Number(process.env.WEB_PORT ?? 5180);
const token = process.env.QT_TOKEN;

export default defineConfig({
	plugins: [tailwindcss(), sveltekit()],
	server: {
		host: true,
		port: webPort,
		strictPort: true,
		proxy: {
			'/v1': {
				target: apiTarget,
				ws: true,
				headers: token ? { Authorization: `Bearer ${token}` } : undefined
			}
		}
	}
});
