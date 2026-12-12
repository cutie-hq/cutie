<script lang="ts">
	// An agent's 8-bit avatar (T-191): sprite `index` from the curated set,
	// as the server assigned it (board.avatarOf). Drawn crisp at any size: a
	// body in the theme's ink with its eyes and mouth in the surface, so it
	// inverts with the mode (dark on light, light on dark) and stays the
	// same face. `idle` greys the body. An index the set doesn't have draws
	// nothing: callers bring their own placeholder. In Classic the same sprite
	// is drawn smooth instead (smoothPaths): one soft body, round eye and
	// mouth dots in `--avatar-tile` (the ground it sits on, else the surface).
	// CSS picks the drawing, so the theme can change under it.
	import { smoothPaths, spritePaths } from '$lib/avatars';

	let { index, idle = false, size = 24, label, class: klass = '' }: { index: number | undefined; idle?: boolean; size?: number; label?: string; class?: string } = $props();
	const p = $derived(index === undefined ? undefined : spritePaths(index));
	const soft = $derived(index === undefined ? undefined : smoothPaths(index));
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
		<g class="crisp">
			<path d={p.body} class="body" />
			<path d={p.eyes} class="eyes" />
			<path d={p.mouth} class="mouth" />
		</g>
		{#if soft}
			<g class="smooth">
				<path d={soft.body} class="body" fill-rule="evenodd" />
				<path d={soft.face} class="face" />
			</g>
		{/if}
	</svg>
{/if}

<style>
	.avatar {
		shape-rendering: crispEdges;
	}
	.smooth {
		display: none;
		shape-rendering: auto;
	}
	:global(:root[data-theme='classic']) .crisp {
		display: none;
	}
	:global(:root[data-theme='classic']) .smooth {
		display: inline;
	}
	.face {
		fill: var(--avatar-tile, var(--surface));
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
