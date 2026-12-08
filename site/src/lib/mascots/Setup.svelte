<!-- /cutie:setup: a gear in place of the antenna that turns on hover. -->
<script lang="ts">
	import Bot from './Bot.svelte';
	let { size = 64, peek = false }: { size?: number; peek?: boolean } = $props();
</script>

<Bot {size} {peek} antenna={false}>
	<rect x="4" y="-3" width="4" height="4" />
	<rect x="5" y="-2" width="2" height="2" fill="#C6F432" />
	<rect x="5" y="1" width="2" height="1" />
	<g class="ga">
		<rect x="5" y="-4" width="2" height="1" />
		<rect x="3" y="-2" width="1" height="2" />
		<rect x="8" y="-2" width="1" height="2" />
	</g>
	<g class="gb">
		<rect x="3" y="-4" width="1" height="1" />
		<rect x="8" y="-4" width="1" height="1" />
		<rect x="3" y="1" width="1" height="1" />
		<rect x="8" y="1" width="1" height="1" />
	</g>
</Bot>
