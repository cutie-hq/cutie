<script lang="ts">
	import { page } from '$app/state';
	import Board from '$lib/components/Board.svelte';
	import ListView from '$lib/components/ListView.svelte';
	import GraphView from '$lib/components/graph/GraphView.svelte';
	import AgentView from '$lib/components/agents/AgentView.svelte';
	import MobileBoard from '$lib/components/mobile/MobileBoard.svelte';
	import MobileList from '$lib/components/mobile/MobileList.svelte';
	import MobileGraph from '$lib/components/mobile/MobileGraph.svelte';
	import { board } from '$lib/store.svelte';
	import { phone } from '$lib/phone.svelte';

	// A fresh load of /tickets/AUTH-n: the full view (opened by the layout)
	// over whichever of board, list, graph or agents was shown last.
</script>

<svelte:head><title>{page.params.id} · cutie</title></svelte:head>
{#if phone.current}
	<!-- On a phone (T-166) the page covers the view, so render its phone form, as /board, /list, /graph and /agents do. -->
	{#if board.lastView === 'list'}<MobileList />{:else if board.lastView === 'graph'}<MobileGraph />{:else if board.lastView === 'agents'}<AgentView />{:else}<MobileBoard />{/if}
{:else if board.lastView === 'list'}
	<ListView />
{:else if board.lastView === 'graph'}
	<GraphView />
{:else if board.lastView === 'agents'}
	<AgentView />
{:else}
	<Board />
{/if}
