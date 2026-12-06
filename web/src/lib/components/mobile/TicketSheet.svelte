<!--
	The ticket on a phone (T-166): a bottom sheet at half height that pulls up
	to full. Expand opens /tickets/<id> as a page (board.view = 'full').
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import BottomSheet from './BottomSheet.svelte';
	import TicketDetail from '../TicketDetail.svelte';

	let { n }: { n: number } = $props();
	let expanded = $state(false);
	// Another ticket opens at half height again.
	$effect.pre(() => {
		void n;
		expanded = false;
	});
</script>

{#if board.tickets.has(n)}
	<BottomSheet open={true} onclose={() => board.closeTicket()} label="{fmtId(n)} details" snap="half" bind:expanded bare>
		<TicketDetail {n} view="panel" phone="sheet" />
	</BottomSheet>
{/if}
