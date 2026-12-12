<script lang="ts">
	import '../app.css';
	import '@fontsource/schibsted-grotesk/400.css';
	import '@fontsource/schibsted-grotesk/500.css';
	import '@fontsource/schibsted-grotesk/600.css';
	import '@fontsource/schibsted-grotesk/700.css';
	import '@fontsource/chivo/400.css';
	import '@fontsource/chivo/500.css';
	import '@fontsource/chivo/600.css';
	import '@fontsource/chivo/700.css';
	import '@fontsource/chivo-mono/400.css';
	import '@fontsource/chivo-mono/500.css';
	import '@fontsource/chivo-mono/600.css';
	import '@fontsource/silkscreen/400.css';
	import '@fontsource/silkscreen/700.css';
	import { ModeWatcher } from 'mode-watcher';
	import { Toaster } from '$lib/components/ui/sonner';
	import { phone } from '$lib/phone.svelte';

	let { children } = $props();
	// On a phone (T-166), toasts sit above the bottom nav (58px) rather than over it.
	const lift = { bottom: 'calc(66px + env(safe-area-inset-bottom))' };
</script>

<ModeWatcher />
{@render children()}
<Toaster position="bottom-right" {...phone.current ? { offset: lift, mobileOffset: lift } : {}} />
