<script lang="ts">
	// One ticket on the floor (T-187): a tiny label block, no text. Hover
	// shows its id and title, a click opens the ticket. On a desk, an orange
	// outline blinks while its lease is about to run out.
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import { expiring } from '$lib/floor/model';
	import { motion } from '$lib/floor/motion';
	import LabelBlock from '../LabelBlock.svelte';

	let { n, leased = false }: { n: number; leased?: boolean } = $props();

	const t = $derived(board.tickets.get(n));
	const block = $derived(t ? board.ticketBlock(t) : { pattern: 'solid' as const });
	const late = $derived(leased && !!t?.lease && expiring(t.lease, board.now));
	const label = $derived(`${fmtId(n)} ${t?.title ?? ''}`);
</script>

<button class="floor-block" class:late title={label} aria-label={label} use:motion.block={n} onclick={() => board.openTicket(n)}>
	<LabelBlock fill={block.fill} pattern={block.pattern} size={14} />
</button>

<style>
	.floor-block {
		position: relative;
		display: block;
		width: 14px;
		height: 14px;
		padding: 0;
		border: 0;
		background: none;
		line-height: 0;
		transform-origin: 50% 100%;
		cursor: pointer;
	}
	.floor-block :global(> span) {
		vertical-align: top;
	}
	/* The expiring outline blinks in two hard frames (CSS steps, no script). */
	.late::after {
		content: '';
		position: absolute;
		inset: -3px;
		border: 2px solid var(--expiring);
		pointer-events: none;
		animation: floor-blink 1s steps(2, jump-none) infinite;
	}
	/* Classic: it follows the block's rounded corners and pulses smoothly. Only
	   the timing changes, so reduced motion's `animation: none` still wins. */
	:global(:root[data-theme='classic']) .late::after {
		border-radius: 7px;
		animation-duration: 0.5s;
		animation-timing-function: ease-in-out;
		animation-direction: alternate;
	}
	@keyframes floor-blink {
		from {
			opacity: 1;
		}
		to {
			opacity: 0;
		}
	}
	@media (prefers-reduced-motion: reduce) {
		.late::after {
			animation: none;
		}
	}
</style>
