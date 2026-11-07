<script lang="ts">
	import { onMount } from 'svelte';
	import { goto } from '$app/navigation';
	import { board } from '$lib/store.svelte';
	import { HttpBackend } from '$lib/backend/http';
	import { onKey } from '$lib/keys';
	import Rail from '$lib/components/Rail.svelte';
	import TopBar from '$lib/components/TopBar.svelte';
	import TicketPanel from '$lib/components/TicketPanel.svelte';
	import CreateDialog from '$lib/components/CreateDialog.svelte';
	import CommandPalette from '$lib/components/CommandPalette.svelte';

	let { children } = $props();

	onMount(async () => {
		if (board.backend) return; // already running (client-side navigation)
		// VITE_QT_BACKEND=mock runs the in-browser simulator instead of qt serve.
		if (import.meta.env.VITE_QT_BACKEND === 'mock') {
			const { MockBackend } = await import('$lib/backend/mock');
			await board.init(new MockBackend(5000));
			// Test hook for driving the simulator from Playwright.
			(window as unknown as { __board: typeof board }).__board = board;
		} else {
			await board.init(new HttpBackend());
		}
	});

	$effect(() => {
		if (board.link === 'signed-out') goto('/signin');
	});

	$effect(() => {
		document.body.classList.toggle('sim-paused', board.sim.paused);
	});
</script>

<svelte:window onkeydown={onKey} />

<div class="flex h-dvh">
	<Rail />
	<main class="flex min-w-0 flex-1 flex-col">
		<TopBar />
		<div class="min-h-0 flex-1">
			{#if board.ready}
				{@render children()}
			{:else if board.loadError}
				<div class="px-4 pt-6">
					<p class="font-medium">The board could not load.</p>
					<p class="mt-1 text-muted-ink">{board.loadError}</p>
					<button class="mt-3 font-medium text-signal hover:underline" onclick={() => location.reload()}>Try again</button>
				</div>
			{:else}
				<p class="px-4 pt-6 text-muted-ink">Loading the board...</p>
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
