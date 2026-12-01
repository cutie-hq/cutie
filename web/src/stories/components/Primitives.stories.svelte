<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { Button } from '$lib/components/ui/button';
	import { Input } from '$lib/components/ui/input';

	const variants = ['default', 'outline', 'secondary', 'ghost', 'destructive', 'link'] as const;
	const sizes = ['xs', 'sm', 'default', 'lg'] as const;

	const { Story } = defineMeta({ title: 'Components/Primitives', parameters: { layout: 'padded' } });
</script>

<!-- The themed shadcn-svelte primitives the app builds on. -->
<Story name="Buttons" asChild>
	<div class="flex flex-col gap-3">
		<div class="flex flex-wrap items-center gap-2">
			{#each variants as variant (variant)}<Button {variant}>{variant}</Button>{/each}
		</div>
		<div class="flex flex-wrap items-center gap-2">
			{#each sizes as size (size)}<Button {size}>{size}</Button>{/each}
			<Button disabled>disabled</Button>
		</div>
	</div>
</Story>

<Story name="Input" asChild>
	<div class="flex flex-col gap-2" style="width: 320px">
		<Input placeholder="cutie_..." />
		<Input value="T-72" />
		<Input placeholder="Disabled" disabled />
	</div>
</Story>
