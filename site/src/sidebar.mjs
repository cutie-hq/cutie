// The hand-ordered parts of the docs sidebar, shared by astro.config.mjs and by
// llms.txt (src/lib/llms.ts), which lists pages in the same order. Groups made
// with `autogenerate` (Deploy, Operate, Reference, Develop) order themselves.
export const startHere = ['docs/introduction', 'docs/quickstart', 'docs/skills', 'docs/concepts'];

export const guides = [
	'docs/guides/local-boards',
	'docs/guides/import',
	'docs/guides/cli',
	'docs/guides/connect-agents',
	'docs/guides/complete-on-merge',
	'docs/guides/webhooks',
	'docs/guides/web-ui',
	'docs/guides/agent-tokens',
	'docs/guides/oidc',
	'docs/guides/ci-without-secrets'
];
