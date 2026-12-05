<!--
	Where a settings flow opens (T-166): a bottom sheet on a phone, a dialog on
	desktop, with the same content. `dismissable={false}` keeps a secret shown
	once on screen until its own buttons close it.
-->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import * as Dialog from '$lib/components/ui/dialog';
	import { phone } from '$lib/phone.svelte';
	import BottomSheet from '$lib/components/mobile/BottomSheet.svelte';

	let {
		open,
		label,
		dismissable = true,
		onclose,
		children
	}: { open: boolean; label: string; dismissable?: boolean; onclose: () => void; children: Snippet } = $props();
</script>

{#if phone.current}
	<BottomSheet {open} {label} {dismissable} {onclose}>
		<div class="pt-1">{@render children()}</div>
	</BottomSheet>
{:else}
	<Dialog.Root open={open} onOpenChange={(o) => !o && onclose()}>
		<Dialog.Content
			class="max-h-[90vh] overflow-y-auto sm:max-w-[480px]"
			showCloseButton={dismissable}
			aria-label={label}
			interactOutsideBehavior={dismissable ? 'close' : 'ignore'}
			escapeKeydownBehavior={dismissable ? 'close' : 'ignore'}
		>
			<Dialog.Title class="sr-only">{label}</Dialog.Title>
			<div>{@render children()}</div>
		</Dialog.Content>
	</Dialog.Root>
{/if}
