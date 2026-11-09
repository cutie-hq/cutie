<script lang="ts">
	// Signal-strength bars: P0 fills all four. Each priority has its own hue
	// (--prio-0..3: red, orange, yellow, grey); the unfilled bars are a faint
	// track in the current text colour.
	let { p, class: klass = '' }: { p: number; class?: string } = $props();
	const names = ['Urgent', 'High', 'Normal', 'Low'];
</script>

<svg viewBox="0 0 14 12" class="h-4 w-[18px] shrink-0 {klass}" role="img" aria-label="P{p} {names[p]}">
	<title>P{p} · {names[p]}</title>
	{#each [0, 1, 2, 3] as i (i)}
		<rect
			x={i * 3.6}
			y={9 - i * 3}
			width="2.8"
			height={3 + i * 3}
			rx="0.6"
			fill={i < 4 - p ? `var(--prio-${p})` : 'currentColor'}
			opacity={i < 4 - p ? 1 : 0.2}
		/>
	{/each}
</svg>
