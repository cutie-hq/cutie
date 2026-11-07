<script lang="ts">
	import '../app.css';
	import '@fontsource/schibsted-grotesk/400.css';
	import '@fontsource/schibsted-grotesk/500.css';
	import '@fontsource/schibsted-grotesk/600.css';
	import '@fontsource/schibsted-grotesk/700.css';
	import { onMount } from 'svelte';
	import { ModeWatcher } from 'mode-watcher';
	import { Toaster } from '$lib/components/ui/sonner';
	import { board } from '$lib/store.svelte';
	import { MockBackend } from '$lib/backend/mock';
	import { onKey } from '$lib/keys';
	import Rail from '$lib/components/Rail.svelte';
	import TopBar from '$lib/components/TopBar.svelte';
	import TicketPanel from '$lib/components/TicketPanel.svelte';
	import CreateDialog from '$lib/components/CreateDialog.svelte';
	import CommandPalette from '$lib/components/CommandPalette.svelte';

	let { children } = $props();

	onMount(() => {
		board.init(new MockBackend(5000));
		// Test hook for driving the mock from Playwright; removed with the mock.
		(window as unknown as { __board: typeof board }).__board = board;
	});

	$effect(() => {
		document.body.classList.toggle('sim-paused', board.sim.paused);
	});
</script>

<ModeWatcher />
<svelte:window onkeydown={onKey} />

<div class="flex h-dvh">
	<Rail />
	<main class="flex min-w-0 flex-1 flex-col">
		<TopBar />
		<div class="min-h-0 flex-1">
			{#if board.ready}
				{@render children()}
			{:else}
				<p class="px-4 pt-6 text-muted-ink">Loading the board…</p>
			{/if}
		</div>
	</main>
</div>

{#if board.ready && board.open !== null}
	<TicketPanel n={board.open} />
{/if}
{#if board.ready}
	<CreateDialog />
	<CommandPalette />
{/if}
<Toaster position="bottom-right" />
