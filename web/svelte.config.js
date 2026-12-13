import adapter from '@sveltejs/adapter-static';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';

/**
 * The web app's Content-Security-Policy (T-214). SvelteKit hashes its own inline bootstrap
 * script and writes the policy into index.html as a <meta> tag; qt serve and qt ui send the
 * same policy as a header, plus frame-ancestors (internal/ui). No inline script may live in
 * app.html: SvelteKit doesn't hash those, so put it in static/ (see theme.js).
 * Styles allow 'unsafe-inline' because Svelte and bits-ui set style attributes.
 */
const csp = {
	mode: /** @type {const} */ ('hash'),
	directives: {
		'default-src': ['self'],
		'script-src': ['self'],
		'style-src': ['self', 'unsafe-inline'],
		'img-src': ['self', 'data:'],
		'font-src': ['self', 'data:'],
		'connect-src': ['self'],
		'worker-src': ['self'],
		'object-src': ['none'],
		'base-uri': ['none'],
		'form-action': ['self']
	}
};

/** @type {import('@sveltejs/kit').Config} */
export default {
	preprocess: vitePreprocess(),
	compilerOptions: { runes: true },
	kit: { adapter: adapter({ fallback: 'index.html' }), csp }
};
