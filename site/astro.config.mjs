import { defineConfig } from 'astro/config';
import starlight from '@astrojs/starlight';
import svelte from '@astrojs/svelte';

// Placeholder origin until the domain is decided (T-173): the same literal
// is in public/robots.txt. The reserved .invalid TLD can never resolve.
const SITE = 'https://site-url.invalid';

// Every page is prerendered to <route>/index.html, which is how Go's
// http.FileServer resolves it. The home page ships no JavaScript.
export default defineConfig({
	site: SITE,
	outDir: 'build',
	trailingSlash: 'always',
	server: { host: process.env.HOST ?? '0.0.0.0', port: Number(process.env.SITE_PORT ?? 5190) },
	integrations: [
		svelte(),
		starlight({
			title: 'cutie docs',
			description: 'Documentation for cutie: a fast, simple ticket board for teams of agents.',
			favicon: '/favicon.svg',
			logo: { src: './src/assets/logo.svg', alt: 'cutie' },
			customCss: ['./src/styles/brand.css', './src/styles/docs.css'],
			components: { ThemeSelect: './src/components/NoThemeSelect.astro' },
			lastUpdated: false,
			social: [{ icon: 'github', label: 'GitHub', href: 'https://github.com/cutie-hq/cutie' }],
			expressiveCode: { themes: ['github-light'], useStarlightUiThemeColors: false },
			sidebar: [
				{ label: 'Start here', items: ['docs/introduction', 'docs/quickstart', 'docs/concepts'] },
				{ label: 'Guides', items: [{ autogenerate: { directory: 'docs/guides' } }] },
				{ label: 'Deploy', items: [{ autogenerate: { directory: 'docs/deploy' } }] },
				{ label: 'Operate', items: [{ autogenerate: { directory: 'docs/operations' } }] },
				{ label: 'Reference', items: [{ autogenerate: { directory: 'docs/reference' } }] },
				{
					label: 'Project',
					items: [
						'docs/troubleshooting',
						{ label: 'Design doc', link: 'https://github.com/cutie-hq/cutie/blob/main/docs/design.md' },
						{ label: 'Contributing', link: 'https://github.com/cutie-hq/cutie/blob/main/CONTRIBUTING.md' },
						{ label: 'Security policy', link: 'https://github.com/cutie-hq/cutie/blob/main/SECURITY.md' },
						{ label: 'GitHub', link: 'https://github.com/cutie-hq/cutie' }
					]
				}
			]
		})
	]
});
