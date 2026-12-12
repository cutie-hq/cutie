<script lang="ts">
	/**
	 * A tiny pixel block with a black edge: a fill colour and a pattern on top.
	 * It only draws; `board.ticketBlock(t)` derives both from a ticket's labels
	 * (the Agent View, T-187). Edges and pattern cells land on whole pixels at
	 * any size, so blocks stay crisp when zoomed. Classic draws it soft
	 * instead: rounded corners, an edge a shade darker than the fill, round
	 * centre dots and diagonal stripes. CSS picks the drawing from both sets
	 * of layers, so the theme can change under it.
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
	/** Classic's layer: the same meaning, softened. */
	const soft = $derived.by(() => {
		switch (pattern) {
			case 'black-centre':
				return 'radial-gradient(circle, #000 0 22%, transparent 24%)';
			case 'white-centre':
				return 'radial-gradient(circle, #fff 0 24%, transparent 26%)';
			case 'checker': {
				const q = Math.max(2, Math.round(size / 7));
				return `repeating-linear-gradient(45deg, ${LIT} 0 ${q}px, transparent ${q}px ${2 * q}px)`;
			}
			default:
				return layer;
		}
	});
	const colour = $derived(fill ?? 'var(--label-none)');
	// One shorthand each: the fill is the colour of its final layer.
	const hard = $derived(`${layer} ${colour}`.trim());
	const softBg = $derived(soft ? `${soft}, ${colour}` : colour);
</script>

<span
	aria-hidden="true"
	class="lb"
	style:display="inline-block"
	style:vertical-align="middle"
	style:box-sizing="border-box"
	style:width="{size}px"
	style:height="{size}px"
	style:border-width="{edge}px"
	style:--lb-fill={colour}
	style:--lb-hard={hard}
	style:--lb-soft={softBg}
	style:--lb-r="{Math.round(size * 0.26)}px"
></span>

<style>
	.lb {
		border-style: solid;
		border-color: #000;
		border-radius: 0;
		background: var(--lb-hard);
	}
	:global(:root[data-theme='classic']) .lb {
		border-color: color-mix(in srgb, var(--lb-fill) 65%, #000);
		border-radius: var(--lb-r);
		background: var(--lb-soft);
	}
</style>
