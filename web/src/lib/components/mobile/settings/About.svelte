<!-- Settings → About on a phone (T-166). -->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import Screen from './Screen.svelte';
	import * as kit from '../kit';
</script>

<Screen title="About">
	<dl class="{kit.dl} rounded-[14px] border border-hairline bg-surface px-4 py-3">
		<dt class="text-muted-ink">Server</dt>
		<dd class="font-mono">{board.serverVersion}</dd>
		<dt class="text-muted-ink">Web UI</dt>
		<dd class="font-mono">{board.uiVersion}</dd>
	</dl>
	{#if board.versionMismatch}
		<p class="mt-3 text-[15px] text-expiring">This page is from a different build than the server. Reload to update it.</p>
	{/if}
</Screen>
