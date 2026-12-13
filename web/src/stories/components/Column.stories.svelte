<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import Column from '$lib/components/Column.svelte';
	import { bootBoard } from '../board';

	/*
	 * The ready column on the in-browser simulator (paused), after its
	 * commander has claimed two tickets there. Claiming never moves a ticket,
	 * so the header counts them: "N leased · M ready" (T-26). Active columns
	 * say "N leased"; other todo columns only "M ready". In brutalist light,
	 * brutalist dark and Classic.
	 */
	const { Story } = defineMeta({ title: 'Components/Column', component: Column, parameters: { layout: 'padded' } });

	let ready: Promise<void> | undefined;
	function claimed(): Promise<void> {
		ready ??= (async () => {
			await bootBoard();
			board.setSpeed(0.05); // 15-minute leases, so they hold while you look
			// The small seed has few ready tickets: add some, then claim two.
			for (let i = 0; i < 6; i++) board.mock!.demo('ready');
			for (let i = 0; i < 2; i++) board.mock!.demo('claim');
			await new Promise((r) => setTimeout(r, 50));
		})();
		return ready;
	}
</script>

{#snippet column()}
	{#await claimed() then}
		{@const status = board.statusById.get(board.readyStatusId)}
		<div data-shot class="flex w-fit bg-ground p-2" style="height: 420px">
			{#if status}<Column {status} />{/if}
		</div>
	{/await}
{/snippet}

<Story name="Ready column, leased (brutalist light)" globals={{ theme: 'light', board: '' }} asChild>{@render column()}</Story>
<Story name="Ready column, leased (brutalist dark)" globals={{ theme: 'dark', board: '' }} asChild>{@render column()}</Story>
<Story name="Ready column, leased (Classic)" globals={{ theme: 'light', board: 'classic' }} asChild>{@render column()}</Story>
