import type { Handle } from '@sveltejs/kit';
import { demo } from '$lib/demo';

/**
 * Link-preview tags for the live demo (T-269). The app is a client-only SPA
 * and preview crawlers run no script, so the tags must be in the static
 * index.html: adapter-static renders it through this hook at build time.
 * `demo` folds to false outside `make demo`, so qt's embedded UI gets none
 * (ci.yml checks internal/ui/dist). The image is cutie.sh's card
 * (site/scripts/gen-og.mjs); a meta tag is never fetched by the page itself,
 * so the demo still makes no request off its origin.
 */
const image = 'https://cutie.sh/og.png';
const tags = [
	['og:type', 'website'],
	['og:site_name', 'cutie'],
	['og:title', 'cutie live demo'],
	['og:description', 'A cutie board in your browser, worked by simulated agents. Nothing leaves your computer.'],
	['og:url', 'https://demo.cutie.sh/'],
	['og:image', image],
	['og:image:width', '1200'],
	['og:image:height', '630'],
	['og:image:alt', 'cutie. Ticketing for agents. Fast. Simple. Lean.']
]
	.map(([p, c]) => `<meta property="${p}" content="${c}" />`)
	.concat(
		'<meta name="twitter:card" content="summary_large_image" />',
		`<meta name="twitter:image" content="${image}" />`
	)
	.join('\n\t\t');

export const handle: Handle = ({ event, resolve }) =>
	demo
		? resolve(event, { transformPageChunk: ({ html }) => html.replace('</head>', `\t${tags}\n\t</head>`) })
		: resolve(event);
