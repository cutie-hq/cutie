<!-- Settings → Labels on a phone (T-166): the desktop list, which fits a phone, on its own screen. -->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { pins } from '$lib/pins.svelte';
	import Screen from './Screen.svelte';
	import Pin from '@lucide/svelte/icons/pin';
	import * as kit from '../kit';

	const counts = $derived.by(() => {
		void board.rev;
		const c = new Map<number, number>();
		for (const t of board.tickets.values()) for (const l of t.labels ?? []) c.set(l, (c.get(l) ?? 0) + 1);
		return c;
	});
	const missingPins = $derived(pins.names.filter((n) => !board.labelByName.has(n)));
</script>

{#snippet pin(name: string, missing = false)}
	{@const pinned = pins.has(name)}
	<button class={kit.row} aria-label="{pinned ? 'Unpin' : 'Pin'} {name}" aria-pressed={pinned} onclick={() => pins.toggle(name)}>
		<Pin class="size-4 shrink-0 {pinned ? 'fill-current text-ink' : 'text-muted-ink/60'}" />
		<span class="min-w-0 flex-1 truncate" class:text-muted-ink={missing}>{name}</span>
		{#if !missing}<span class="tnum text-[14px] text-muted-ink">{(counts.get(board.labelByName.get(name)?.id ?? 0) ?? 0).toLocaleString()}</span>{/if}
	</button>
{/snippet}

<Screen title="Labels" intro="Created on first use. Pin a label to show it as a one-tap filter; pins are yours, in this browser only.">
	{#if board.labels.length || missingPins.length}
		<div class={kit.rows}>
			{#each board.labels as l (l.id)}{@render pin(l.name)}{/each}
			{#each missingPins as name (name)}{@render pin(name, true)}{/each}
		</div>
	{:else}
		<p class={kit.hint}>No labels yet. A label is created the first time a ticket uses it.</p>
	{/if}
</Screen>
