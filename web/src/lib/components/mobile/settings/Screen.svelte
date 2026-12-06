<!--
	One phone Settings screen (T-166): back to the index, an optional action
	(Add, Invite...), the title and what the section is for, then its rows.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import ChevronLeft from '@lucide/svelte/icons/chevron-left';

	let { title, intro, action, children }: { title: string; intro?: string; action?: Snippet; children: Snippet } = $props();
</script>

<div class="h-full overflow-y-auto overscroll-contain pb-8">
	<div class="flex h-[52px] items-center pr-2 pl-1">
		<a href="/settings" class="flex h-11 items-center gap-0.5 px-2 text-[16px] text-signal"><ChevronLeft class="size-5" />Settings</a>
		<span class="flex-1"></span>
		{@render action?.()}
	</div>
	<div class="px-4 pt-2">
		<h1 class="text-[28px] leading-[1.1] font-bold tracking-[-0.02em]">{title}</h1>
		{#if intro}<p class="mt-2 text-[15px] text-muted-ink">{intro}</p>{/if}
	</div>
	<div class="mt-4 px-4">
		{@render children()}
	</div>
</div>
