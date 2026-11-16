<script lang="ts">
	import * as Dialog from '$lib/components/ui/dialog';
	import { Button } from '$lib/components/ui/button';
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import TicketDetail from './TicketDetail.svelte';
	import TicketId from './TicketId.svelte';

	/**
	 * The full view: the ticket over a dimmed board, linkable as /tickets/AUTH-n.
	 * Esc, the backdrop and the close button all close it.
	 */
	let { n }: { n: number } = $props();

	const found = $derived(board.tickets.has(n));

	// Esc in a field belongs to the field (the title and description cancel their edit); it doesn't close the view.
	function onEscapeKeydown(e: KeyboardEvent) {
		// bits-ui hands over a cloned event with no target: look at focus instead.
		const t = document.activeElement;
		if (t instanceof HTMLElement && t.closest('input, textarea, select, [contenteditable="true"]')) {
			e.preventDefault();
			t.blur();
		}
	}
</script>

<Dialog.Root
	open={true}
	onOpenChange={(o) => {
		if (!o) board.closeTicket();
	}}
>
	<Dialog.Content
		data-ticket-full
		showCloseButton={false}
		{onEscapeKeydown}
		class="flex h-[90vh] w-[90vw] max-w-none flex-col gap-0 overflow-hidden bg-surface p-0 sm:max-w-none"
	>
		<Dialog.Title class="sr-only">{fmtId(n)}</Dialog.Title>
		<Dialog.Description class="sr-only">Ticket {fmtId(n)} in full view</Dialog.Description>
		{#if found}
			<TicketDetail {n} view="full" />
		{:else}
			<div class="flex h-full flex-col items-center justify-center gap-2 p-6 text-center">
				<p class="text-[15px] font-semibold"><TicketId {n} /> not found</p>
				<p class="text-muted-ink">It may have been deleted, or the link has a typo.</p>
				<Button variant="outline" size="sm" class="mt-2" onclick={() => board.closeTicket()}>Back to the board</Button>
			</div>
		{/if}
	</Dialog.Content>
</Dialog.Root>
