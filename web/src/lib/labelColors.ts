import type { Label } from '$lib/types';

/** How many label hues app.css defines (`--label-0` … `--label-11`). */
export const LABEL_COLORS = 12;

/**
 * Each `key:value` label's colour index: the n-th value created under its
 * key gets n mod LABEL_COLORS. `labels` must be in creation order, which is
 * the snapshot's order, with labels new to the page appended as they arrive.
 * A value never moves, so its colour is static. Labels without a key get no
 * entry.
 */
export function labelColorIndexes(labels: readonly Label[]): Map<string, number> {
	const out = new Map<string, number>();
	const perKey = new Map<string, number>();
	for (const { name } of labels) {
		const i = name.indexOf(':');
		if (i <= 0) continue;
		const key = name.slice(0, i);
		const n = perKey.get(key) ?? 0;
		perKey.set(key, n + 1);
		out.set(name, n % LABEL_COLORS);
	}
	return out;
}
