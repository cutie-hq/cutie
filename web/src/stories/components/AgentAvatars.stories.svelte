<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import AgentAvatar from '$lib/components/AgentAvatar.svelte';
	import { AVATARS } from '$lib/avatars';

	/*
	 * The agent avatar set (T-191), busy and idle, in each theme's light and
	 * dark variant side by side: a dark sprite with light features on a light
	 * ground, the same face inverted on a dark one. Each panel takes its
	 * theme's real tokens from app.css: they're read by switching <html> to
	 * that theme for a moment, since Classic's tokens hang off <html> only.
	 */
	const { Story } = defineMeta({ title: 'Components/Agent avatars', parameters: { layout: 'fullscreen' } });

	const ALL = Array.from({ length: AVATARS }, (_, i) => i);
	const THEMES = [
		{ name: 'cutie light', dark: false, board: '' },
		{ name: 'cutie dark', dark: true, board: '' },
		{ name: 'Classic light', dark: false, board: 'classic' },
		{ name: 'Classic dark', dark: true, board: 'classic' }
	];
	const TOKENS = ['--ink', '--surface', '--muted-ink', '--ground', '--hairline'];

	/** The theme's tokens as an inline style, read from <html> switched to it and then put back. */
	function tokens(t: (typeof THEMES)[number]): string {
		const el = document.documentElement;
		const was = { dark: el.classList.contains('dark'), board: el.dataset.theme };
		el.classList.toggle('dark', t.dark);
		el.dataset.theme = t.board;
		const cs = getComputedStyle(el);
		const style = TOKENS.map((v) => `${v}: ${cs.getPropertyValue(v).trim()}`).join('; ');
		el.classList.toggle('dark', was.dark);
		if (was.board === undefined) delete el.dataset.theme;
		else el.dataset.theme = was.board;
		return style;
	}
</script>

<script lang="ts">
	const panels = THEMES.map((t) => ({ ...t, style: tokens(t) }));
</script>

<Story name="Light and dark" asChild>
	<div style="display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; padding: 12px">
		{#each panels as t (t.name)}
			<section style="{t.style}; display: flex; flex-direction: column; gap: 8px; padding: 12px; background: var(--ground); color: var(--ink); border: 1px solid var(--hairline)">
				<h2 style="margin: 0; font-size: 12px; color: var(--muted-ink)">{t.name}</h2>
				{#each [false, true] as idle (idle)}
					<div style="display: flex; flex-wrap: wrap; gap: 8px; padding: 8px; background: var(--surface)">
						{#each ALL as i (i)}
							<AgentAvatar index={i} {idle} size={32} label="avatar {i}{idle ? ', idle' : ''}" />
						{/each}
					</div>
				{/each}
			</section>
		{/each}
	</div>
</Story>
