import type { StorybookConfig } from '@storybook/sveltekit';

/**
 * Storybook is a dev-only tool (T-144): nothing here reaches internal/ui/dist
 * or the qt binary. msw's service worker is served from ./public, never from
 * web/static, so it can't end up in the embedded UI. svelte.config.js strips
 * TypeScript with esbuild under Storybook (see the note there).
 */
const config: StorybookConfig = {
	framework: '@storybook/sveltekit',
	stories: ['../src/**/*.stories.svelte'],
	addons: ['@storybook/addon-svelte-csf', '@storybook/addon-themes', 'msw-storybook-addon'],
	staticDirs: ['./public'],
	core: { disableTelemetry: true }
};

export default config;
