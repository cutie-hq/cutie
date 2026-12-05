<script lang="ts">
	import GraphView from '$lib/components/graph/GraphView.svelte';
	import MobileGraph from '$lib/components/mobile/MobileGraph.svelte';
	import { board } from '$lib/store.svelte';
	import { phone } from '$lib/phone.svelte';

	board.rememberView('graph');
</script>

<svelte:head><title>Graph · cutie</title></svelte:head>
{#if phone.current}<MobileGraph />{:else}<GraphView />{/if}
