<script lang="ts">
	import { page } from '$app/state';
	import { Button } from '$lib/components/ui/button';
	import { board } from '$lib/store.svelte';
	import FilterBar from './FilterBar.svelte';
	import LiveIndicator from './LiveIndicator.svelte';
	import PinnedLabels from './PinnedLabels.svelte';
	import SharedBanner from './SharedBanner.svelte';
	import Plus from '@lucide/svelte/icons/plus';

	const views = [
		{ href: '/board', label: 'Board', key: 'b' },
		{ href: '/list', label: 'List', key: 'l' },
		{ href: '/graph', label: 'Graph', key: 'g' },
		{ href: '/agents', label: 'Agents', key: 'a' }
	];
	const onTickets = $derived(page.url.pathname !== '/settings');
	// A fresh /tickets/AUTH-n draws the last view behind the full view.
	const current = $derived(page.url.pathname.startsWith('/tickets/') ? `/${board.lastView}` : page.url.pathname);
	// The project in view (the rail picks it); with one project there is nothing to say.
	const project = $derived(board.projects.length > 1 && board.currentProject !== null ? board.projectById.get(board.currentProject) : undefined);
</script>

{#if onTickets && board.shared}
	<SharedBanner />
{/if}
<header class="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-2 px-4 pt-3 pb-2">
	<h1 class="text-[15px] font-semibold">
		{board.workspace}{#if project && onTickets}<span class="font-normal text-muted-ink"> / </span><span title="Tickets {project.prefix}-n">{project.name}</span>{/if}
	</h1>
	{#if onTickets}
		<nav class="inline-flex h-8 items-center rounded-md bg-muted p-0.5 brut:p-0" aria-label="View">
			{#each views as v (v.href)}
				<a
					href={board.viewHref(v.href)}
					class="inline-flex h-full items-center rounded px-3 text-[12.5px] text-muted-ink hover:text-ink"
					class:!bg-surface={current === v.href}
					class:!text-ink={current === v.href}
					class:font-medium={current === v.href}
					aria-current={current === v.href ? 'page' : undefined}
					title="{v.label} ({v.key})">{v.label}</a
				>
			{/each}
		</nav>
		<FilterBar />
	{:else}
		<span class="text-muted-ink">Settings</span>
	{/if}
	<div class="ml-auto flex items-center gap-2">
		<LiveIndicator />
		{#if board.canCreate}
			<Button size="sm" onclick={() => (board.creating = true)} title="Create ticket (c)">
				<Plus class="size-4" /> Create ticket
			</Button>
		{:else if board.ready && !board.canWrite}
			<span class="rounded-md bg-muted px-2 py-1 text-[12px] text-muted-ink" title="Your token can read but not change tickets">View only</span>
		{/if}
	</div>
</header>
{#if onTickets}
	<PinnedLabels />
{/if}
