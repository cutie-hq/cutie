// node --test (npm run test:unit): the demo's settings (T-259).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { BANNER_KEY, DEMO_TICKETS, MAX_TICKETS, MOCK_TICKETS, bannerDismissed, dismissBanner, seedSize, sessionStore } from './demo-config.ts';

test('seedSize: 5,000 outside the demo, override ignored', () => {
	assert.equal(MOCK_TICKETS, 5000);
	assert.equal(seedSize(false), MOCK_TICKETS);
	assert.equal(seedSize(false, '500'), MOCK_TICKETS);
});

test('seedSize: the demo size by default', () => {
	assert.equal(seedSize(true), DEMO_TICKETS);
	assert.equal(seedSize(true, ''), DEMO_TICKETS);
});

test('seedSize: a valid override in the demo', () => {
	assert.equal(seedSize(true, '500'), 500);
	assert.equal(seedSize(true, '1'), 1);
	assert.equal(seedSize(true, String(MAX_TICKETS)), MAX_TICKETS);
});

test('seedSize: an invalid override falls back to the demo size', () => {
	for (const bad of ['0', '-5', '1.5', 'lots', String(MAX_TICKETS + 1), 'Infinity', ' '])
		assert.equal(seedSize(true, bad), DEMO_TICKETS, bad);
});

function memory() {
	const m = new Map<string, string>();
	return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v), m };
}

test('banner: shown until dismissed, then hidden for the session', () => {
	const s = memory();
	assert.equal(bannerDismissed(s), false);
	dismissBanner(s);
	assert.equal(s.m.get(BANNER_KEY), '1');
	assert.equal(bannerDismissed(s), true);
});

test('banner: no storage, or storage that throws, shows it and never throws', () => {
	const throwing = {
		getItem: () => {
			throw new Error('SecurityError');
		},
		setItem: () => {
			throw new Error('QuotaExceededError');
		}
	};
	assert.equal(bannerDismissed(null), false);
	assert.equal(bannerDismissed(undefined), false);
	assert.equal(bannerDismissed(throwing), false);
	assert.doesNotThrow(() => dismissBanner(throwing));
	assert.doesNotThrow(() => dismissBanner(null));
});

test('sessionStore: null when the browser blocks site data, instead of throwing', (t) => {
	const g = globalThis as Record<string, unknown>;
	const saved = Object.getOwnPropertyDescriptor(g, 'sessionStorage');
	t.after(() => (saved ? Object.defineProperty(g, 'sessionStorage', saved) : delete g.sessionStorage));

	const s = memory();
	Object.defineProperty(g, 'sessionStorage', { value: s, configurable: true });
	assert.equal(sessionStore(), s);

	Object.defineProperty(g, 'sessionStorage', {
		get() {
			throw new Error('SecurityError');
		},
		configurable: true
	});
	assert.equal(sessionStore(), null);
	assert.equal(bannerDismissed(sessionStore()), false);
	assert.doesNotThrow(() => dismissBanner(sessionStore()));
});
