<script lang="ts">
	import Board from '$lib/components/Board.svelte';
	import { board } from '$lib/store.svelte';

	board.rememberView('board');
</script>

<svelte:head><title>Board · quick-ticket</title></svelte:head>
<Board />
