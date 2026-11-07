import { sveltekit } from '@sveltejs/kit/vite';
import tailwindcss from '@tailwindcss/vite';
import { defineConfig } from 'vite';

/**
 * `qt serve` is the only server. Vite proxies the API and the live socket to
 * it so the browser talks to one origin and there is no CORS to configure.
 */
const apiTarget = process.env.QT_API_PROXY_TARGET ?? 'http://127.0.0.1:8080';
const webPort = Number(process.env.WEB_PORT ?? 5180);

export default defineConfig({
	plugins: [tailwindcss(), sveltekit()],
	server: {
		host: true,
		port: webPort,
		strictPort: true,
		proxy: {
			'/v1': { target: apiTarget, changeOrigin: true },
			'/ws': { target: apiTarget, changeOrigin: true, ws: true }
		}
	}
});
