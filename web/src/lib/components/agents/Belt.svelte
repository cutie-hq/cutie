<script lang="ts">
	// The belt (T-187): the ready queue in claim order, as blocks rolling
	// across the top of the floor. Only the blocks that fit are drawn; the
	// count is the whole queue.
	import FloorBlock from './FloorBlock.svelte';

	let { label, total, shown, width = $bindable(0) }: { label: string; total: number; shown: number[]; width?: number } = $props();
</script>

<section class="belt" aria-label="Ready queue: {total} ticket{total === 1 ? '' : 's'}">
	<span class="pixel label">{label} ▸ {total}</span>
	<div class="track" bind:clientWidth={width}>
		{#each shown as n (n)}<FloorBlock {n} />{/each}
	</div>
</section>

<style>
	.belt {
		display: flex;
		align-items: center;
		gap: 12px;
		border: 2px solid var(--hairline);
		background: #000;
		color: #fff;
		padding: 8px 12px;
	}
	.label {
		flex: none;
		font-family: var(--pixel-font);
		font-size: 13px;
		color: var(--lime);
	}
	.track {
		display: flex;
		min-width: 0;
		flex: 1;
		gap: 3px;
		overflow: hidden;
		/* A block's height plus the padding: an empty belt keeps its height. */
		min-height: calc(14px + 8px + 4px);
		border-block: 2px dashed #565656;
		padding: 4px 0;
	}
</style>
