// First, before any route module: SvelteKit's app entry imports this
// statically, while layouts and pages load in parallel afterwards.
import '$lib/storage-guard';
