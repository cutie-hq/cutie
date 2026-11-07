<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { dnd } from '$lib/dnd.svelte';
	import Column from './Column.svelte';

	let el = $state<HTMLElement | null>(null);
	$effect(() => {
		dnd.hscroll = el;
		return () => (dnd.hscroll = null);
	});
</script>

<div bind:this={el} class="flex h-full gap-2 overflow-x-auto overflow-y-hidden px-3 pt-2 pb-3">
	{#each board.ordered as s (s.id)}
		<Column status={s} />
	{/each}
</div>
