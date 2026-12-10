<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { pins } from '$lib/pins.svelte';
	import Pin from '@lucide/svelte/icons/pin';

	/*
	 * Your pinned labels as one-click filters, under the filter bar. Each chip
	 * toggles its label in the board's label filter: the same state as the
	 * Labels menu, so the two always agree.
	 */
</script>

{#if pins.labels.length}
	<div class="flex shrink-0 flex-wrap items-center gap-1.5 px-4 pb-2 text-[12px]" role="group" aria-label="Pinned labels">
		<span class="inline-flex text-muted-ink" title="Your pinned labels (this browser)"><Pin class="size-3.5" /></span>
		{#each pins.labels as l (l.id)}
			{@const on = board.labelFilter.includes(l.id)}
			<button
				type="button"
				class="inline-flex h-6 max-w-[16rem] items-center rounded-full brut:rounded-none border px-2.5 {on
					? 'border-ink/40 bg-muted text-ink'
					: 'border-hairline bg-surface text-muted-ink hover:text-ink'}"
				aria-pressed={on}
				title={on ? `Stop filtering by ${l.name}` : `Filter by ${l.name}`}
				onclick={() => board.toggleLabel(l.id)}><span class="truncate">{l.name}</span></button
			>
		{/each}
		<a href="/settings#labels" class="px-1 text-muted-ink hover:text-ink hover:underline">Edit</a>
	</div>
{/if}
