import { defineConfig, devices } from '@playwright/test';

/**
 * The UI smoke suite: happy paths plus the odd special failure, under ~30 s.
 * Global setup builds qt with the UI and serves a temp workspace on a free
 * port; see e2e/global-setup.ts. Run it with `make test-web`.
 */
export default defineConfig({
	testDir: 'e2e',
	globalSetup: './e2e/global-setup.ts',
	forbidOnly: !!process.env.CI,
	retries: 0,
	timeout: 15_000,
	expect: { timeout: 5_000 },
	reporter: [['list'], ['html', { open: 'never' }]],
	use: { trace: 'retain-on-failure' },
	projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }]
});
