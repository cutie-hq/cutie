<!-- /cutie:commander: a captain's cap that lifts on hover. -->
<script lang="ts">
	import Bot from './Bot.svelte';
	let { size = 128, peek = false }: { size?: number; peek?: boolean } = $props();
</script>

<Bot {size} {peek} antenna={false}>
	<g class="cap">
		<rect x="3" y="-2" width="6" height="1" />
		<rect x="2" y="-1" width="8" height="2" />
		<rect x="5" y="-1" width="2" height="1" fill="#C6F432" />
		<rect x="0" y="1" width="12" height="1" />
	</g>
</Bot>
