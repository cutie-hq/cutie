<!--
	The phone's top bar (T-166) on Board, List, Graph and Agents: the workspace (tap
	to switch project), the live state, Filters (with the number active) and
	Create.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import LiveIndicator from '../LiveIndicator.svelte';
	import Funnel from '@lucide/svelte/icons/funnel';
	import { activeFilters } from './FilterChips.svelte';
	import Plus from '@lucide/svelte/icons/plus';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import SharedBanner from '../SharedBanner.svelte';

	const project = $derived(board.projects.length > 1 && board.currentProject !== null ? board.projectById.get(board.currentProject) : undefined);
	const active = $derived(activeFilters().length);
	const switchable = $derived(board.projects.length > 1 || board.isAdmin);
</script>

<header class="flex h-[52px] shrink-0 items-center gap-1 pr-2 pl-4">
	<h1 class="min-w-0">
		<button
			class="flex h-11 max-w-full min-w-0 items-center gap-1 text-left disabled:cursor-default"
			disabled={!switchable}
			onclick={() => (phoneUi.projects = true)}
			aria-label="{board.workspace}{project ? `, ${project.name}` : ''}{switchable ? ': switch project' : ''}"
		>
			<span class="truncate text-[20px] font-bold tracking-[-0.01em]">{board.workspace}</span>
			{#if project}<span class="truncate text-[15px] text-muted-ink">/ {project.prefix}</span>{/if}
			{#if switchable}<ChevronDown class="size-4 shrink-0 text-muted-ink" />{/if}
		</button>
	</h1>
	<LiveIndicator compact />
	<span class="flex-1"></span>
	{#if board.ready && !board.canWrite}
		<span class="rounded-md bg-muted px-2 py-1 text-[12px] text-muted-ink">View only</span>
	{/if}
	<button class="relative grid size-11 place-items-center" aria-label="Filters" onclick={() => (phoneUi.filters = 'open')}>
		<Funnel class="size-5" />
		{#if active}
			<span
				class="tnum absolute top-1 right-0.5 min-w-[18px] rounded-full bg-signal px-1 text-center text-[11px] leading-[18px] text-primary-foreground"
				aria-label="{active} active">{active}</span
			>
		{/if}
	</button>
	{#if board.canCreate}
		<button
			class="grid size-10 place-items-center rounded-[10px] bg-primary text-primary-foreground"
			aria-label="Create ticket"
			onclick={() => (board.creating = true)}
		>
			<Plus class="size-5" strokeWidth={2.2} />
		</button>
	{/if}
</header>
{#if board.shared}
	<SharedBanner />
{/if}
