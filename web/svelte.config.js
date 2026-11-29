import adapter from '@sveltejs/adapter-static';
import { vitePreprocess } from '@sveltejs/vite-plugin-svelte';

/** @type {import('@sveltejs/kit').Config} */
export default {
	// Under Storybook only (its CLI sets STORYBOOK=true), esbuild strips <script lang="ts">
	// before Svelte does: Svelte 5.39 + esrap 2.4 print a definite assignment
	// (`let x!: T`) as `let x!;`, and the Svelte CSF addon's runtime uses one.
	preprocess: vitePreprocess({ script: process.env.STORYBOOK === 'true' }),
	compilerOptions: { runes: true },
	kit: { adapter: adapter({ fallback: 'index.html' }) }
};
