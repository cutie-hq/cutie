<!-- /cutie:pair: looks up at a mouse cursor that taps on hover. -->
<script lang="ts">
	import Bot from './Bot.svelte';
	let { size = 64, peek = false }: { size?: number; peek?: boolean } = $props();
</script>

<Bot {size} {peek} eyes={false}>
	<rect x="2" y="3" width="2" height="2" />
	<rect x="6" y="3" width="2" height="2" />
	<g class="cursor">
		<rect x="-2" y="-4" width="1" height="1" />
		<rect x="-2" y="-3" width="2" height="1" />
		<rect x="-2" y="-2" width="3" height="1" />
		<rect x="-2" y="-1" width="4" height="1" />
		<rect x="-1" y="0" width="2" height="1" />
		<rect x="0" y="1" width="1" height="1" />
	</g>
</Bot>
