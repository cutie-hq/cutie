<script lang="ts">
	/**
	 * A tiny pixel block with a black edge: a fill colour and a pattern on top.
	 * It only draws; `board.ticketBlock(t)` derives both from a ticket's labels
	 * (the Agent View, T-187). Edges and pattern cells land on whole pixels at
	 * any size, so blocks stay crisp when zoomed.
	 */
	import type { BlockPattern } from '$lib/labelColors';

	let {
		fill,
		pattern = 'solid',
		size = 14
	}: {
		/** A CSS colour, usually `var(--label-N)`; the neutral when absent. */
		fill?: string;
		/** Solid, a black or white centre, a 50% white checker, or a lit top half. */
		pattern?: BlockPattern;
		/** The side in CSS pixels. */
		size?: number;
	} = $props();

	const LIT = 'rgb(255 255 255 / 0.5)';

	const edge = $derived(Math.max(1, Math.round(size / 14)));
	const inner = $derived(size - 2 * edge);
	/** A square of about `frac` of the side, on whole pixels and exactly centred. */
	const centre = (frac: number) => inner - 2 * Math.round((inner - frac * size) / 2);
	const layer = $derived.by(() => {
		switch (pattern) {
			case 'black-centre':
				return `linear-gradient(#000, #000) center / ${centre(0.4)}px ${centre(0.4)}px no-repeat`;
			case 'white-centre':
				return `linear-gradient(#fff, #fff) center / ${centre(0.46)}px ${centre(0.46)}px no-repeat`;
			case 'checker': {
				const cell = Math.max(1, Math.round(inner / 3));
				return `conic-gradient(${LIT} 25%, transparent 0 50%, ${LIT} 0 75%, transparent 0) 0 0 / ${2 * cell}px ${2 * cell}px`;
			}
			case 'lit-top':
				return `linear-gradient(${LIT}, ${LIT}) top / 100% ${Math.round(inner / 2)}px no-repeat`;
			default:
				return '';
		}
	});
	// One shorthand: the fill is the colour of its final (only) layer.
	const background = $derived(`${layer} ${fill ?? 'var(--label-none)'}`.trim());
</script>

<span
	aria-hidden="true"
	style:display="inline-block"
	style:vertical-align="middle"
	style:box-sizing="border-box"
	style:width="{size}px"
	style:height="{size}px"
	style:border="{edge}px solid #000"
	style:border-radius="0"
	style:background
></span>
