<script lang="ts">
	/**
	 * A ticket drawn as a tiny pixel block (the Agent View, T-187): the fill is
	 * its area's label colour (`board.labelColor`), the pattern its kind. Bug
	 * has a black centre, docs a white one, chore a translucent white checker,
	 * perf a lit top half, and feature or any other kind is solid. Edges and
	 * pattern cells land on whole pixels at any size, so blocks stay crisp when
	 * zoomed.
	 */
	let {
		fill,
		kind,
		size = 14
	}: {
		/** A CSS colour, usually `var(--label-N)`; the neutral when absent. */
		fill?: string;
		/** The ticket's `kind:` value (bug, docs, chore, perf, ...). */
		kind?: string;
		/** The side in CSS pixels. */
		size?: number;
	} = $props();

	const LIT = 'rgb(255 255 255 / 0.5)';

	const edge = $derived(Math.max(1, Math.round(size / 14)));
	const inner = $derived(size - 2 * edge);
	/** A square of about `frac` of the side, on whole pixels and exactly centred. */
	const centre = (frac: number) => inner - 2 * Math.round((inner - frac * size) / 2);
	const pattern = $derived.by(() => {
		switch (kind) {
			case 'bug':
				return `linear-gradient(#000, #000) center / ${centre(0.4)}px ${centre(0.4)}px no-repeat`;
			case 'docs':
				return `linear-gradient(#fff, #fff) center / ${centre(0.46)}px ${centre(0.46)}px no-repeat`;
			case 'chore': {
				const cell = Math.max(1, Math.round(inner / 3));
				return `conic-gradient(${LIT} 25%, transparent 0 50%, ${LIT} 0 75%, transparent 0) 0 0 / ${2 * cell}px ${2 * cell}px`;
			}
			case 'perf':
				return `linear-gradient(${LIT}, ${LIT}) top / 100% ${Math.round(inner / 2)}px no-repeat`;
			default:
				return '';
		}
	});
	// One shorthand: the fill is the colour of its final (only) layer.
	const background = $derived(`${pattern} ${fill ?? 'var(--label-none)'}`.trim());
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
