<!-- /cutie:review and /cutie:review-loop: glasses whose lenses glint on hover. -->
<script lang="ts">
	import Bot from './Bot.svelte';
	let { size = 64, peek = false }: { size?: number; peek?: boolean } = $props();
</script>

<Bot {size} {peek} eyes={false}>
	<rect x="2" y="3" width="3" height="3" />
	<rect x="3" y="4" width="1" height="1" fill="#C6F432" class="lens" />
	<rect x="7" y="3" width="3" height="3" />
	<rect x="8" y="4" width="1" height="1" fill="#C6F432" class="lens" />
	<rect x="5" y="4" width="2" height="1" />
</Bot>
