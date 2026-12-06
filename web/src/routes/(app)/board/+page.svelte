<script lang="ts">
	import Board from '$lib/components/Board.svelte';
	import MobileBoard from '$lib/components/mobile/MobileBoard.svelte';
	import { board } from '$lib/store.svelte';
	import { phone } from '$lib/phone.svelte';

	board.rememberView('board');
</script>

<svelte:head><title>Board · cutie</title></svelte:head>
{#if phone.current}<MobileBoard />{:else}<Board />{/if}
