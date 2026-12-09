import { defineConfig, devices } from '@playwright/test';

/**
 * The UI smoke suite: every main interaction once, on its happy path, plus
 * a few pinned failures, under ~30 s. Policy: AGENTS.md "Verifying changes"
 * and docs/design.md §12 ("UI smoke suite"). Global setup builds qt with the
 * UI and serves one temp server on a free port that every spec shares, fully
 * parallel; see e2e/global-setup.ts. Run it with `make test-web`.
 */
export default defineConfig({
	testDir: 'e2e',
	globalSetup: './e2e/global-setup.ts',
	fullyParallel: true,
	forbidOnly: !!process.env.CI,
	retries: 0,
	timeout: 15_000,
	expect: { timeout: 5_000 },
	reporter: [['list'], ['html', { open: 'never' }]],
	use: { trace: 'retain-on-failure' },
	projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }]
});
