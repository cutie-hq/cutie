<script lang="ts" generics="K">
	import type { Snippet } from 'svelte';

	/*
	 * Fixed-row-height windowing. Only rows in view (plus overscan) exist in the
	 * DOM, so a 5,000-card backlog costs the same to render as a 20-card one.
	 */
	let {
		keys,
		rowHeight,
		pad = 0,
		overscan = 6,
		row,
		after,
		header,
		headerHeight = 0,
		scroller = $bindable(null),
		class: klass = ''
	}: {
		keys: K[];
		rowHeight: number;
		pad?: number;
		overscan?: number;
		row: Snippet<[K, number]>;
		after?: Snippet;
		/** Sticky header rendered inside the scroller, so it shares its width. */
		header?: Snippet;
		headerHeight?: number;
		scroller?: HTMLElement | null;
		class?: string;
	} = $props();

	let top = $state(0);
	let height = $state(0);

	const start = $derived(Math.max(0, Math.floor((top - headerHeight - pad) / rowHeight) - overscan));
	const end = $derived(Math.min(keys.length, Math.ceil((top + height - headerHeight - pad) / rowHeight) + overscan));
	const visible = $derived.by(() => {
		const out: { k: K; i: number }[] = [];
		for (let i = start; i < end; i++) out.push({ k: keys[i], i });
		return out;
	});

	export function scrollToIndex(i: number) {
		if (!scroller) return;
		const y = headerHeight + pad + i * rowHeight;
		if (y - headerHeight < scroller.scrollTop) scroller.scrollTop = y - headerHeight - pad;
		else if (y + rowHeight > scroller.scrollTop + height) scroller.scrollTop = y + rowHeight - height + pad;
	}
</script>

<div
	bind:this={scroller}
	bind:clientHeight={height}
	onscroll={(e) => (top = (e.currentTarget as HTMLElement).scrollTop)}
	class="overflow-y-auto overscroll-contain {klass || 'relative h-full'}"
>
	{#if header}
		<div class="sticky top-0 z-20" style:height="{headerHeight}px">{@render header()}</div>
	{/if}
	<div style:height="{pad * 2 + keys.length * rowHeight}px" class="relative">
		{#each visible as v (v.k)}
			<div class="absolute inset-x-0" style:top="{pad + v.i * rowHeight}px" style:height="{rowHeight}px">
				{@render row(v.k, v.i)}
			</div>
		{/each}
		{@render after?.()}
	</div>
</div>
