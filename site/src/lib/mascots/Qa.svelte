<!-- /cutie:qa: a bug net with a bug in it that buzzes on hover. -->
<script lang="ts">
	import Bot from './Bot.svelte';
	let { size = 64, peek = false }: { size?: number; peek?: boolean } = $props();
</script>

<Bot {size} {peek}>
	<rect x="11" y="5" width="1" height="1" />
	<rect x="12" y="0" width="1" height="5" />
	<rect x="10" y="-4" width="4" height="4" />
	<rect x="11" y="-3" width="2" height="2" fill="#fff" />
	<rect x="11" y="-3" width="1" height="1" fill="#C6F432" class="bug" />
</Bot>
