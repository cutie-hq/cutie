<!--
  The 12×12 one-bit robot every mascot is built on, drawn in a 16×16 viewBox
  (-2,-4) so props can stick out above and to the sides. Variants add their
  props as children. With `peek` it sits at the lower right of its .peekbox
  card with a one-art-pixel white outline, and hops twice on hover.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';

	let {
		size = 64,
		peek = false,
		antenna = true,
		eyes = true,
		tight = false,
		class: cls = '',
		children
	}: {
		size?: number;
		peek?: boolean;
		antenna?: boolean;
		eyes?: boolean;
		/** Crop to the bare 12×12 robot (no room for props), as in the header logo. */
		tight?: boolean;
		class?: string;
		children?: Snippet;
	} = $props();
</script>

<svg
	class={['px', peek && 'peek', cls]}
	viewBox={tight ? '0 0 12 12' : '-2 -4 16 16'}
	width={size}
	height={size}
	style:--o={peek ? `${size / 16}px` : undefined}
	aria-hidden="true"
>
	{#if antenna}<rect x="5" y="0" width="2" height="2" />{/if}
	<rect x="1" y="2" width="10" height="7" />
	<rect x="2" y="3" width="8" height="5" fill="#fff" />
	<rect x="3" y="9" width="6" height="3" />
	{#if eyes}
		<g class="eyes"><rect x="3" y="4" width="2" height="2" /><rect x="7" y="4" width="2" height="2" /></g>
	{/if}
	<rect x="5" y="6" width="2" height="1" />
	{@render children?.()}
</svg>

<style>
	svg {
		shape-rendering: crispEdges;
		display: block;
	}
	.peek {
		position: absolute;
		right: 18px;
		bottom: 0;
		filter: drop-shadow(var(--o) 0 0 #fff) drop-shadow(calc(-1 * var(--o)) 0 0 #fff)
			drop-shadow(0 var(--o) 0 #fff) drop-shadow(0 calc(-1 * var(--o)) 0 #fff);
	}
	.peek :global(:is(.eyes, .cap, .cursor, .bug)) {
		transform-box: fill-box;
		transform-origin: 50% 100%;
	}
	.peek :global(.gb) {
		opacity: 0;
	}

	/* Frame-stepped hover: two hops plus each prop's own move, then still. */
	@keyframes hop {
		0% { transform: translateY(0) scale(1.06, 0.94); }
		20% { transform: translateY(-12.5%); }
		40% { transform: translateY(-18.75%); }
		60% { transform: translateY(-12.5%); }
		80% { transform: translateY(0); }
	}
	@keyframes -global-blink {
		0%, 60% { transform: none; }
		70% { transform: scaleY(0.5); }
		80% { transform: none; }
	}
	@keyframes -global-lift {
		0%, 20% { transform: none; }
		40% { transform: translateY(-1px); }
		60% { transform: none; }
	}
	@keyframes -global-glint {
		0% { fill: #c6f432; }
		50% { fill: #fff; }
	}
	@keyframes -global-buzz {
		0% { transform: none; }
		25% { transform: translateX(1px); }
		50% { transform: translate(1px, 1px); }
		75% { transform: translateY(1px); }
	}
	@keyframes -global-tap {
		0% { transform: none; }
		50% { transform: translate(1px, 1px); }
	}
	@keyframes -global-turnA {
		0% { opacity: 1; }
		50% { opacity: 0; }
	}
	@keyframes -global-turnB {
		0% { opacity: 0; }
		50% { opacity: 1; }
	}
	:global(.peekbox:hover) .peek {
		animation: hop 0.6s steps(1, end) 2;
		transform-origin: 50% 100%;
	}
	:global(.peekbox:hover) .peek :global(.eyes) { animation: blink 1.2s steps(1, end) 1; }
	:global(.peekbox:hover) .peek :global(.cap) { animation: lift 0.6s steps(1, end) 2; }
	:global(.peekbox:hover) .peek :global(.lens) { animation: glint 0.3s steps(1, end) 4; }
	:global(.peekbox:hover) .peek :global(.bug) { animation: buzz 0.4s steps(1, end) 3; }
	:global(.peekbox:hover) .peek :global(.cursor) { animation: tap 0.3s steps(1, end) 4; }
	:global(.peekbox:hover) .peek :global(.ga) { animation: turnA 0.3s steps(1, end) 4; }
	:global(.peekbox:hover) .peek :global(.gb) { animation: turnB 0.3s steps(1, end) 4; }

	@media (prefers-reduced-motion: reduce) {
		.peek,
		.peek :global(*) {
			animation: none !important;
		}
	}
</style>
