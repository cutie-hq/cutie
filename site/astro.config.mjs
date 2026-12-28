import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import { startHere, guides } from './src/sidebar.mjs';
import svelte from '@astrojs/svelte';
import sitemap from '@astrojs/sitemap';
import starlightRapidoc from '@rapidoc/starlight';
import { readFileSync } from 'node:fs';

// The site's origin (GitHub Pages, T-173): the same origin is in
// public/robots.txt.
const SITE = 'https://cutie.sh';

// The API reference is drawn from the repo's own OpenAPI document. Its server is
// the relative '/', which would be the docs host here, so name the address
// `qt serve` listens on by default. "Try" is off: a browser on this site is a
// different origin, and cutie's API sends no CORS headers (only the OAuth
// endpoints do), so a call from here would fail.
const openapi = JSON.parse(readFileSync(new URL('../docs/openapi.json', import.meta.url), 'utf8'));
openapi.servers = [{ url: 'http://localhost:8080', description: 'qt serve, on its default address' }];

// Every page is prerendered to <route>/index.html, which is how Go's
// http.FileServer resolves it. The home page ships no JavaScript of its own
// (the production build adds Plausible's, T-262: components/Analytics.astro).
export default defineConfig({
	site: SITE,
	outDir: 'build',
	trailingSlash: 'always',
	server: { host: process.env.HOST ?? '0.0.0.0', port: Number(process.env.SITE_PORT ?? 5190) },
	integrations: [
		svelte(),
		// Starlight adds its own sitemap unless it finds one here. The API explorer's
		// OAuth popup page is noindex, so it stays out (T-252).
		sitemap({ filter: (page) => !page.endsWith('/oauth-receiver/') }),
		starlight({
			title: 'cutie docs',
			description: 'Documentation for cutie: a fast, simple ticket board for teams of agents.',
			favicon: '/favicon.svg',
			logo: { src: './src/assets/logo.svg', alt: 'cutie' },
			customCss: ['./src/styles/brand.css', './src/styles/docs.css'],
			components: {
				ThemeSelect: './src/components/NoThemeSelect.astro',
				Footer: './src/components/Footer.astro',
				Head: './src/components/Head.astro'
			},
			head: [
				{ tag: 'link', attrs: { rel: 'alternate', type: 'text/plain', href: '/llms.txt', title: 'llms.txt' } }
			],
			plugins: [
				// One page, /docs/reference/api-explorer/, linked from the Reference
				// group. The plugin's own sidebar group would land after Project and
				// list every operation, so RapiDoc's navigation sits in the page instead:
				// the page shows one operation at a time and needs a way to pick one.
				starlightRapidoc({
					uiPath: '/docs/reference/api-explorer',
					spec: openapi,
					title: 'API explorer',
					sidebar: false,
					options: { allowTry: false, allowServerSelection: false, showSideNav: true }
				}),
			],
			lastUpdated: false,
			routeMiddleware: './src/routeData.ts',
			social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/cutie-hq/cutie' }],
			expressiveCode: { themes: ['github-light'], useStarlightUiThemeColors: false },
			sidebar: [
				{ label: 'Start here', items: startHere },
				{
					// Listed by hand: the provider pages under guides/oidc/ are linked from
					// the OIDC guide, and stay out of the sidebar.
					label: 'Guides',
					items: guides
				},
				{ label: 'Deploy', items: [{ autogenerate: { directory: 'docs/deploy' } }] },
				{ label: 'Operate', items: [{ autogenerate: { directory: 'docs/operations' } }] },
				{
					label: 'Reference',
					items: [{ autogenerate: { directory: 'docs/reference' } }, { label: 'API explorer', link: '/docs/reference/api-explorer/' }]
				},
				{ label: 'Develop', items: [{ autogenerate: { directory: 'docs/develop' } }] },
				{
					label: 'Project',
					items: [
						'docs/troubleshooting',
						{ label: 'Design doc', link: 'https://github.com/cutie-hq/cutie/blob/main/docs/design.md' },
						{ label: 'Contributing', link: 'https://github.com/cutie-hq/cutie/blob/main/CONTRIBUTING.md' },
						{ label: 'Security policy', link: 'https://github.com/cutie-hq/cutie/blob/main/SECURITY.md' },
						{ label: 'GitHub', link: 'https://github.com/cutie-hq/cutie' },
						{ label: 'llms.txt', link: '/llms.txt' }
					]
				}
			]
		})
	]
});
