import { defineConfig, devices } from '@playwright/test';

/**
 * The app is started outside the test runner (compose test profile), so there
 * is deliberately no `webServer` entry here.
 *
 * E2E_BASE_URL points at the running app; the default matches the published
 * port of the compose test profile.
 */
const baseURL = process.env.E2E_BASE_URL ?? 'http://localhost:8081';

export default defineConfig({
  testDir: '.',
  testMatch: '**/*.spec.ts',
  // The specs share backend state through fixed identities only per test;
  // parallel workers would still race on the SQLite writer, so stay serial.
  fullyParallel: false,
  workers: process.env.CI ? 1 : undefined,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: process.env.CI
    ? [['github'], ['html', { open: 'never' }]]
    : [['list'], ['html', { open: 'never' }]],
  use: {
    baseURL,
    headless: true,
    trace: 'on-first-retry',
    screenshot: 'only-on-failure',
    video: 'off',
    // The compose profile may terminate TLS with a self-signed certificate.
    ignoreHTTPSErrors: true,
  },
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'], headless: true },
    },
  ],
});
