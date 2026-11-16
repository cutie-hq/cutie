<script lang="ts">
	import TicketId from './TicketId.svelte';

	/** A line of text around one ticket id, for toast titles: the id renders through TicketId, so it can be copied. */
	let { n, before = '', after = '' }: { n: number; before?: string; after?: string } = $props();
</script>

{before}<TicketId {n} />{after}
