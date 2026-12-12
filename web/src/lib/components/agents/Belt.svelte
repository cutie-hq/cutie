<script lang="ts">
	// The belt (T-187): the ready queue in claim order, as blocks rolling
	// across the top of the floor. Only the blocks that fit are drawn; the
	// count is the whole queue. Classic styles it like a board column's
	// header (a category bar, the name, the count) over a rounded trough.
	import FloorBlock from './FloorBlock.svelte';

	let { label, total, shown, width = $bindable(0) }: { label: string; total: number; shown: number[]; width?: number } = $props();
</script>

<section class="belt" aria-label="Ready queue: {total} ticket{total === 1 ? '' : 's'}">
	<span class="label"><span class="bar" aria-hidden="true"></span><span>{label}</span><span class="sep">{' ▸ '}</span><span class="total">{total}</span></span>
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
		text-transform: uppercase;
	}
	.bar {
		display: none;
		width: 3px;
		height: 14px;
		border-radius: 9999px;
		background: var(--cat-todo);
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
	:global(:root[data-theme='classic']) .belt {
		border: 1px solid var(--hairline);
		border-radius: var(--radius);
		background: var(--surface);
		color: var(--ink);
	}
	:global(:root[data-theme='classic']) .label {
		display: flex;
		align-items: center;
		gap: 8px;
		font-weight: 600;
		color: var(--ink);
		text-transform: none;
	}
	:global(:root[data-theme='classic']) .bar {
		display: block;
	}
	:global(:root[data-theme='classic']) .sep {
		display: none;
	}
	:global(:root[data-theme='classic']) .total {
		font-size: 12px;
		font-weight: 400;
		color: var(--muted-ink);
		font-variant-numeric: tabular-nums;
	}
	/* A trough. Its side inset is a transparent border, which clientWidth
	   leaves out, so the count of blocks that fit stays exact. */
	:global(:root[data-theme='classic']) .track {
		border-block: 0;
		border-inline: 6px solid transparent;
		border-radius: 6px;
		background: var(--ground);
		padding: 6px 0;
	}
</style>
