<script lang="ts">
	// An agent's 8-bit avatar (T-191): sprite `index` from the curated set,
	// as the server assigned it (board.avatarOf). Drawn crisp at any size: a
	// body in the theme's ink with its eyes and mouth in the surface, so it
	// inverts with the mode (dark on light, light on dark) and stays the
	// same face. `idle` greys the body. An index the set doesn't have draws
	// nothing: callers bring their own placeholder.
	import { spritePaths } from '$lib/avatars';

	let { index, idle = false, size = 24, label, class: klass = '' }: { index: number | undefined; idle?: boolean; size?: number; label?: string; class?: string } = $props();
	const p = $derived(index === undefined ? undefined : spritePaths(index));
</script>

{#if p}
	<svg
		viewBox="0 0 8 8"
		width={size}
		height={size}
		class="avatar shrink-0 {klass}"
		class:idle
		role={label ? 'img' : undefined}
		aria-label={label}
		aria-hidden={label ? undefined : 'true'}
	>
		<path d={p.body} class="body" />
		<path d={p.eyes} class="eyes" />
		<path d={p.mouth} class="mouth" />
	</svg>
{/if}

<style>
	.avatar {
		shape-rendering: crispEdges;
	}
	.body {
		fill: var(--ink);
	}
	.eyes,
	.mouth {
		fill: var(--surface);
	}
	.idle .body {
		fill: var(--muted-ink);
	}
</style>
