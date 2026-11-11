<script lang="ts">
	import GraphView from '$lib/components/graph/GraphView.svelte';
	import { board } from '$lib/store.svelte';

	board.rememberView('graph');
</script>

<svelte:head><title>Graph · quick-ticket</title></svelte:head>
<GraphView />
