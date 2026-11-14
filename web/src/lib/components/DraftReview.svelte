<script lang="ts">
	import * as Dialog from '$lib/components/ui/dialog';
	import { Button } from '$lib/components/ui/button';
	import type { Draft } from '$lib/drafts.svelte';
	import { when } from '$lib/stash';

	/**
	 * A restored draft beside the field's current value, which changed after
	 * the draft began. Nothing is saved from here except by "Replace with my
	 * version".
	 */
	let {
		open,
		label,
		current,
		draft,
		onclose,
		onreplace,
		onedit,
		ondiscard
	}: {
		open: boolean;
		label: 'title' | 'description';
		current: string;
		draft: Draft;
		onclose: () => void;
		onreplace: () => void;
		onedit: () => void;
		ondiscard: () => void;
	} = $props();

	/** Lines shown per side of the change; a longer change is cut short. */
	const MAX = 200;

	/**
	 * What changed from the draft's base to the current value: the common
	 * leading and trailing lines trimmed, the differing middle shown. Linear,
	 * so a multi-megabyte description costs a split, not a quadratic diff.
	 */
	const diff = $derived.by(() => {
		const a = draft.base.split('\n');
		const b = current.split('\n');
		let head = 0;
		while (head < a.length && head < b.length && a[head] === b[head]) head++;
		let tail = 0;
		while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++;
		return { line: head + 1, removed: a.slice(head, a.length - tail), added: b.slice(head, b.length - tail) };
	});

	const pane = 'max-h-[40vh] min-h-16 overflow-auto rounded-md border border-hairline px-3 py-2 font-mono text-[12.5px] leading-relaxed whitespace-pre-wrap';
</script>

<Dialog.Root {open} onOpenChange={(o) => !o && onclose()}>
	<Dialog.Content class="sm:max-w-[960px]">
		<Dialog.Header>
			<Dialog.Title>Review your unsaved {label}</Dialog.Title>
			<Dialog.Description>
				Your edit from {when(draft.from)} began before the {label} changed. Nothing is saved unless you choose to replace it.
			</Dialog.Description>
		</Dialog.Header>
		<div class="grid min-w-0 gap-3 md:grid-cols-2">
			<section class="min-w-0" aria-label="Current {label}">
				<h3 class="mb-1 text-[12.5px] font-medium text-muted-ink">Current</h3>
				<div class={pane}>{current}</div>
			</section>
			<section class="min-w-0" aria-label="Your draft">
				<h3 class="mb-1 text-[12.5px] font-medium text-signal">Your draft · {when(draft.from)}</h3>
				<div class={pane}>{draft.value}</div>
			</section>
		</div>
		<details class="min-w-0 text-[12.5px]">
			<summary class="text-muted-ink hover:text-ink">What changed since you started (from line {diff.line})</summary>
			<div class="mt-1 max-h-[30vh] overflow-auto rounded-md border border-hairline py-1 font-mono text-[12px] leading-relaxed">
				{#each diff.removed.slice(0, MAX) as l, i (i)}
					<div class="px-3 whitespace-pre-wrap text-destructive line-through decoration-destructive/40">− {l}</div>
				{/each}
				{#if diff.removed.length > MAX}<div class="px-3 text-muted-ink">… {diff.removed.length - MAX} more removed</div>{/if}
				{#each diff.added.slice(0, MAX) as l, i (i)}
					<div class="px-3 whitespace-pre-wrap bg-signal-wash">+ {l}</div>
				{/each}
				{#if diff.added.length > MAX}<div class="px-3 text-muted-ink">… {diff.added.length - MAX} more added</div>{/if}
			</div>
		</details>
		<Dialog.Footer class="mt-2 flex-wrap gap-2">
			<Button variant="outline" class="sm:mr-auto" onclick={ondiscard}>Discard my draft</Button>
			<Button variant="outline" onclick={onedit}>Edit my version</Button>
			<Button onclick={onreplace}>Replace with my version</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
