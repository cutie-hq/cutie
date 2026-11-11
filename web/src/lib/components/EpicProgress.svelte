<script lang="ts">
	import type { Progress } from '$lib/store.svelte';

	// An epic's derived progress: one segment per category, in the category
	// hues (which elsewhere appear only as thin rules). Cancelled work is left
	// out of the total.
	let { pr, h = 3 }: { pr: Progress; h?: number } = $props();
	const total = $derived(Math.max(1, pr.total - pr.cancelled));
	const pct = (x: number) => `${(x / total) * 100}%`;
</script>

<span
	class="flex w-full gap-px overflow-hidden rounded-full bg-muted"
	style:height="{h}px"
	role="img"
	aria-label="{pr.done} of {pr.total - pr.cancelled} done, {pr.active} in progress"
>
	{#if pr.done}<span class="seg" style:width={pct(pr.done)} style:background="var(--cat-done)"></span>{/if}
	{#if pr.active}<span class="seg" style:width={pct(pr.active)} style:background="var(--cat-active)"></span>{/if}
</span>

<style>
	.seg {
		height: 100%;
		flex: none;
		transition: width 300ms ease;
	}
	@media (prefers-reduced-motion: reduce) {
		.seg {
			transition: none;
		}
	}
</style>
