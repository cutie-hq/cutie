<script lang="ts">
	import { mode, setMode, setTheme, userPrefersMode } from 'mode-watcher';
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
	import Moon from '@lucide/svelte/icons/moon';
	import Sun from '@lucide/svelte/icons/sun';
	import { currentTheme, modes, themes } from '$lib/theme';

	let { class: className = '' }: { class?: string } = $props();
</script>

<DropdownMenu.Root>
	<DropdownMenu.Trigger class={className} title="Theme" aria-label="Theme">
		{#if mode.current === 'dark'}<Sun class="size-[18px]" />{:else}<Moon class="size-[18px]" />{/if}
	</DropdownMenu.Trigger>
	<DropdownMenu.Content side="right" align="end" class="w-44">
		<DropdownMenu.Label class="text-[12px] font-normal text-muted-ink">Theme</DropdownMenu.Label>
		<DropdownMenu.RadioGroup value={currentTheme()} onValueChange={setTheme}>
			{#each themes as t (t.value)}
				<DropdownMenu.RadioItem value={t.value}>{t.label}</DropdownMenu.RadioItem>
			{/each}
		</DropdownMenu.RadioGroup>
		<DropdownMenu.Separator />
		<DropdownMenu.Label class="text-[12px] font-normal text-muted-ink">Mode</DropdownMenu.Label>
		<DropdownMenu.RadioGroup value={userPrefersMode.current} onValueChange={(v) => setMode(v as 'light' | 'dark' | 'system')}>
			{#each modes as m (m.value)}
				<DropdownMenu.RadioItem value={m.value}>{m.label}</DropdownMenu.RadioItem>
			{/each}
		</DropdownMenu.RadioGroup>
	</DropdownMenu.Content>
</DropdownMenu.Root>
