<script lang="ts">
	import { fmtId } from '$lib/types';

	/**
	 * A ticket's id as the UI shows it (AUTH-12). Every id label renders
	 * through this, which marks it for IdCopy: the one copy button the app
	 * shows beside whichever id is hovered. No state or listeners here, so a
	 * board of 20k cards pays nothing for it.
	 */
	let { n, class: cls = '' }: { n: number; class?: string } = $props();

	const id = $derived(fmtId(n));
</script>

<span class="tnum {cls}" data-tid={id}>{id}</span>
