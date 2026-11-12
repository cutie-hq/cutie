<script lang="ts">
	import { page } from '$app/state';
	import Board from '$lib/components/Board.svelte';
	import ListView from '$lib/components/ListView.svelte';
	import GraphView from '$lib/components/graph/GraphView.svelte';
	import { board } from '$lib/store.svelte';

	// A fresh load of /tickets/AUTH-n: the full view (opened by the layout)
	// over whichever of board, list or graph was shown last.
</script>

<svelte:head><title>{page.params.id} · quick-ticket</title></svelte:head>
{#if board.lastView === 'list'}
	<ListView />
{:else if board.lastView === 'graph'}
	<GraphView />
{:else}
	<Board />
{/if}
