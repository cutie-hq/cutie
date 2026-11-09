<script lang="ts">
	import ListView from '$lib/components/ListView.svelte';
	import { board } from '$lib/store.svelte';

	board.rememberView('list');
</script>

<svelte:head><title>List · quick-ticket</title></svelte:head>
<ListView />
