<script lang="ts">
	import * as Dialog from '$lib/components/ui/dialog';
	import { Button } from '$lib/components/ui/button';
	import type { Snippet } from 'svelte';

	/**
	 * Asks before an irreversible action. `onconfirm` resolves true when it
	 * succeeded (the dialog closes) or false to keep it open (the caller has
	 * already shown why). `children`, when given, sits between the
	 * description and the buttons (an option the action takes).
	 */
	let {
		open = $bindable(false),
		title,
		description,
		confirmLabel,
		onconfirm,
		children
	}: {
		open?: boolean;
		title: string;
		description: string;
		confirmLabel: string;
		onconfirm: () => Promise<boolean>;
		children?: Snippet;
	} = $props();

	let busy = $state(false);

	async function confirm() {
		if (busy) return;
		busy = true;
		try {
			if (await onconfirm()) open = false;
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="sm:max-w-[440px]" showCloseButton={false}>
		<Dialog.Header>
			<Dialog.Title>{title}</Dialog.Title>
			<Dialog.Description>{description}</Dialog.Description>
		</Dialog.Header>
		{@render children?.()}
		<Dialog.Footer class="mt-2">
			<Button variant="outline" onclick={() => (open = false)}>Cancel</Button>
			<Button variant="destructive" disabled={busy} onclick={confirm}>{confirmLabel}</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
