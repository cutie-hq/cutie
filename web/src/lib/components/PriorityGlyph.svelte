<script lang="ts">
	// Signal-strength bars: P0 fills all four. Urgency reads at a glance
	// without spending colour, which is reserved for the live lease.
	let { p, class: klass = '' }: { p: number; class?: string } = $props();
	const names = ['Urgent', 'High', 'Normal', 'Low'];
</script>

<svg viewBox="0 0 14 12" class="h-3 w-3.5 shrink-0 {klass}" role="img" aria-label="P{p} {names[p]}">
	<title>P{p} · {names[p]}</title>
	{#each [0, 1, 2, 3] as i (i)}
		<rect
			x={i * 3.6}
			y={9 - i * 3}
			width="2.4"
			height={3 + i * 3}
			rx="0.6"
			fill="currentColor"
			opacity={i < 4 - p ? (p === 0 ? 1 : 0.85) : 0.2}
			class={p === 0 && i < 4 ? 'text-destructive' : ''}
		/>
	{/each}
</svg>
