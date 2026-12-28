import { seedSize } from './demo-config';

/**
 * The live demo build (T-259, `make demo`): MockBackend with a banner, and
 * nothing that needs a server. A literal comparison, so Vite folds it and
 * qt's own build drops every demo branch.
 */
export const demo = import.meta.env.VITE_CUTIE_DEMO === '1';

/** The simulator's board size (VITE_CUTIE_DEMO_TICKETS overrides it in the demo, to re-measure). */
export const seed = seedSize(demo, import.meta.env.VITE_CUTIE_DEMO_TICKETS);
