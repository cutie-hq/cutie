<script lang="ts">
	import ListView from '$lib/components/ListView.svelte';
	import MobileList from '$lib/components/mobile/MobileList.svelte';
	import { board } from '$lib/store.svelte';
	import { phone } from '$lib/phone.svelte';

	board.rememberView('list');
</script>

<svelte:head><title>List · cutie</title></svelte:head>
{#if phone.current}<MobileList />{:else}<ListView />{/if}
