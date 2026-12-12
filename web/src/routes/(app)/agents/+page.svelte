<script lang="ts">
	import AgentView from '$lib/components/agents/AgentView.svelte';
	import { board } from '$lib/store.svelte';

	board.rememberView('agents');
</script>

<svelte:head><title>Agents · cutie</title></svelte:head>
<AgentView />
