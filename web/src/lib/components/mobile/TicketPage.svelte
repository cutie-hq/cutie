<!--
	/tickets/<id> on a phone (T-166): the ticket as a page, with the sheet's
	layout. Back returns to the view it was opened from.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import TicketDetail from '../TicketDetail.svelte';
	import ChevronLeft from '@lucide/svelte/icons/chevron-left';

	let { n }: { n: number } = $props();
	const back = $derived({ board: 'Board', list: 'List', graph: 'Graph', agents: 'Agents' }[board.lastView] ?? 'Board');
</script>

<div class="fixed inset-x-0 top-[var(--demo-top,0px)] bottom-0 z-40 flex flex-col bg-surface" role="region" aria-label="{fmtId(n)} details">
	<div class="flex h-[52px] shrink-0 items-center border-b border-hairline px-1">
		<button class="flex h-11 items-center gap-0.5 px-2 text-[16px] text-signal" onclick={() => board.closeTicket()}>
			<ChevronLeft class="size-5" />{back}
		</button>
	</div>
	{#if board.tickets.has(n)}
		<TicketDetail {n} view="full" phone="page" />
	{:else}
		<div class="px-5 pt-8">
			<p class="text-[17px] font-semibold">{fmtId(n)} not found</p>
			<p class="mt-1 text-muted-ink">It may have been deleted, or the link has a typo.</p>
		</div>
	{/if}
</div>
