<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { internId } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import IdCopy from '$lib/components/IdCopy.svelte';
	import LabelChip from '$lib/components/LabelChip.svelte';
	import PriorityGlyph from '$lib/components/PriorityGlyph.svelte';
	import { bootBoard } from '../board';

	// Intern ids only after the board has booted: the simulator's seed needs
	// a fresh registry, and stories share one page (../board.ts).
	const { Story } = defineMeta({ title: 'Components/Chips', parameters: { layout: 'padded' }, loaders: [bootBoard] });
</script>

<!-- IdCopy is mounted once per app; hovering an id shows its copy button (T-72). -->
<Story name="Ticket id" asChild>
	<p class="text-[13px] text-muted-ink">Hover the id: <TicketId n={internId('T-72')} class="font-medium text-ink" /></p>
	<IdCopy />
</Story>

<!-- Clicking toggles the label in the board filter (aria-pressed). -->
<Story name="Label chips" asChild>
	<div class="flex gap-1 text-[11.5px] text-muted-ink">
		<LabelChip id={1} name="area:web" />
		<LabelChip id={2} name="kind:bug" />
		<LabelChip id={3} name="qa:required" />
	</div>
</Story>

<Story name="Priority glyphs" asChild>
	<div class="flex flex-col gap-2 text-[13px]">
		{#each [0, 1, 2, 3] as p (p)}
			<span class="flex items-center gap-2"><PriorityGlyph {p} /> P{p}</span>
		{/each}
	</div>
</Story>
