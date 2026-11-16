<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import Layers from '@lucide/svelte/icons/layers';

	/**
	 * A child's epic on a card or list row. Clicking it opens the epic
	 * without opening the card underneath. `short` shows the id only.
	 */
	let { n, short = false, class: cls = '' }: { n: number; short?: boolean; class?: string } = $props();

	const title = $derived(board.tickets.get(n)?.title);
</script>

<button
	type="button"
	class="inline-flex shrink items-center gap-1 overflow-hidden rounded bg-muted px-1.5 py-px text-[11.5px] text-ink hover:bg-ink/10 {cls}"
	title="In epic {fmtId(n)} {title ?? ''}"
	onclick={(e) => {
		e.stopPropagation();
		board.openTicket(n);
	}}
>
	<Layers class="size-3 shrink-0" />
	<TicketId {n} class="shrink-0" />
	{#if !short && title}<span class="truncate">{title}</span>{/if}
</button>
