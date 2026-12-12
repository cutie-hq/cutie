<script lang="ts">
	// The idle desk's stand-in for an identity that has never leased (so has
	// no avatar, T-191): a pixel "z" over an empty seat. Not one of the sprites.
	let { size = 32 }: { size?: number } = $props();
</script>

<svg viewBox="0 0 8 8" width={size} height={size} aria-hidden="true">
	<path d="M3 1h3v1h-1v1h-1v1h2v1h-3v-1h1v-1h1v-1h-2z" />
	<path d="M1 6h6v1h-6z" class="seat" />
</svg>

<style>
	svg {
		shape-rendering: crispEdges;
		fill: var(--muted-ink);
	}
	.seat {
		opacity: 0.6;
	}
</style>
