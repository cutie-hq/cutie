<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import type { LinkState } from '$lib/types';
	import LiveIndicator from '$lib/components/LiveIndicator.svelte';
	import { bootBoard } from '../board';

	/*
	 * The top bar's connection dot. It reads the board store, so each story
	 * boots the simulator and then sets the link state and the agents' pause.
	 */
	const states: Record<string, { link: LinkState; paused?: boolean }> = {
		Live: { link: 'live' },
		Paused: { link: 'live', paused: true },
		Reconnecting: { link: 'reconnecting' },
		'Signed out': { link: 'signed-out' }
	};

	const { Story } = defineMeta({
		title: 'Components/LiveIndicator',
		component: LiveIndicator,
		parameters: { layout: 'padded' },
		loaders: [
			async ({ name }) => {
				await bootBoard();
				const s = states[name] ?? states.Live;
				board.link = s.link;
				board.sim.paused = !!s.paused;
				return {};
			}
		]
	});
</script>

<Story name="Live" />
<Story name="Paused" />
<Story name="Reconnecting" />
<Story name="Signed out" />
<Story name="Compact" args={{ compact: true }} />
