import type { Preview } from '@storybook/sveltekit';
import { withThemeByClassName } from '@storybook/addon-themes';
import { mswLoader } from 'msw-storybook-addon/csf3';
import { setupWorker } from 'msw/browser';
import '../src/app.css';
import '@fontsource/schibsted-grotesk/400.css';
import '@fontsource/schibsted-grotesk/500.css';
import '@fontsource/schibsted-grotesk/600.css';
import '@fontsource/schibsted-grotesk/700.css';
import '@fontsource/chivo/400.css';
import '@fontsource/chivo/500.css';
import '@fontsource/chivo/600.css';
import '@fontsource/chivo/700.css';
import '@fontsource/chivo-mono/400.css';
import '@fontsource/chivo-mono/500.css';
import '@fontsource/chivo-mono/600.css';
import '@fontsource/silkscreen/400.css';
import '@fontsource/silkscreen/700.css';

/**
 * The app's global CSS and fonts, as routes/+layout.svelte loads them. The
 * theme toolbar toggles the `.dark` class on <html>, and the board toolbar
 * sets `data-theme` (cutie or Classic), which is what mode-watcher does in
 * the app. Each story mocks its network through
 * `parameters.msw.handlers`; the loader resets them between stories. Only
 * an unmocked API call warns, not Vite's own module requests.
 */
async function startWorker() {
	const worker = setupWorker();
	await worker.start({
		quiet: true,
		onUnhandledRequest: (req, print) => {
			if (new URL(req.url).pathname.startsWith('/v1/')) print.warning();
		}
	});
	return worker;
}

const preview: Preview = {
	loaders: [mswLoader(startWorker)],
	globalTypes: {
		board: {
			description: 'Board theme',
			toolbar: { title: 'Board', icon: 'paintbrush', items: [{ value: '', title: 'cutie' }, { value: 'classic', title: 'Classic' }], dynamicTitle: true }
		}
	},
	initialGlobals: { board: '' },
	decorators: [
		withThemeByClassName({ themes: { light: '', dark: 'dark' }, defaultTheme: 'light' }),
		(story, ctx) => {
			document.documentElement.dataset.theme = ctx.globals.board ?? '';
			return story();
		}
	],
	parameters: { layout: 'fullscreen' }
};

export default preview;
