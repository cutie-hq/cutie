<!-- /cutie:skill, and the header logo: the plain robot. -->
<script lang="ts">
	import Bot from './Bot.svelte';
	let { size = 64, peek = false, tight = false }: { size?: number; peek?: boolean; tight?: boolean } = $props();
</script>

<Bot {size} {peek} {tight} />
