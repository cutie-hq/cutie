<!-- The phone's project switcher (T-166): what the Rail does on desktop. -->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { board } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import BottomSheet from './BottomSheet.svelte';
	import Check from '@lucide/svelte/icons/check';
	import Plus from '@lucide/svelte/icons/plus';

	function show(id: number | null) {
		board.showProject(id);
		phoneUi.projects = false;
	}
	const row = 'flex h-[52px] w-full items-center gap-3 border-b border-hairline/70 text-left text-[16px]';
</script>

<BottomSheet bind:open={phoneUi.projects} label="Projects" title="Projects">
	<div class="mt-2">
		{#if board.projects.length > 1}
			{@const on = board.currentProject === null}
			<button class={row} onclick={() => show(null)} aria-current={on ? 'true' : undefined}>
				<span class="flex-1" class:font-semibold={on}>All projects</span>
				{#if on}<Check class="size-5 text-signal" />{/if}
			</button>
		{/if}
		{#each board.projects as p (p.id)}
			{@const on = board.currentProject === p.id || board.projects.length === 1}
			<button class={row} onclick={() => show(board.projects.length === 1 ? null : p.id)} aria-current={on ? 'true' : undefined}>
				<span class="w-14 font-mono text-[13px] text-muted-ink">{p.prefix}</span>
				<span class="min-w-0 flex-1 truncate" class:font-semibold={on}>{p.name}</span>
				{#if on}<Check class="size-5 text-signal" />{/if}
			</button>
		{/each}
		{#if board.isAdmin}
			<button
				class="{row} border-b-0 text-signal"
				onclick={() => {
					phoneUi.projects = false;
					goto('/settings#projects');
				}}
			>
				<Plus class="size-5" /> New project
			</button>
		{/if}
	</div>
</BottomSheet>
