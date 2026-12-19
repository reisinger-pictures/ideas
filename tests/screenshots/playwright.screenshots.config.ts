// Playwright config for the UI-review screenshot set of Ideas.
//
// Deliberately SEPARATE from tests/e2e/playwright.config.ts: this set only
// captures screenshots for a visual review and must never run inside the
// functional E2E suite. It does not import or extend that config.
//
// The app is started outside the runner (compose test profile), so there is no
// `webServer` entry. E2E_BASE_URL must be the exact origin the server knows as
// IDEAS_PUBLIC_URL (127.0.0.1, not localhost), otherwise the Origin check
// rejects mutations.
//
// outputDir mirrors tests/screenshots/ui-review.config.ts (SCREENSHOT_OUTPUT_DIR)
// and is gitignored. Playwright wipes it at the start of every run, so never
// park anything else inside it.
import { defineConfig, devices } from '@playwright/test';

const baseURL = process.env.E2E_BASE_URL ?? 'http://127.0.0.1:8081';

export default defineConfig({
  testDir: '.',
  testMatch: '**/*.spec.ts',
  // The screenshot seeds write to the same SQLite database as the E2E suite;
  // parallel workers would race on the writer. One worker also keeps the
  // test-login calls of the seeds and the page login modest.
  fullyParallel: false,
  workers: 1,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  timeout: 120_000,
  expect: { timeout: 15_000 },
  // Screenshot-only reporter: no HTML report, no traces, no videos.
  reporter: process.env.CI ? [['github'], ['list']] : [['list']],
  use: {
    baseURL,
    headless: true,
    ignoreHTTPSErrors: true,
    trace: 'off',
    video: 'off',
    screenshot: 'off',
  },
  outputDir: 'test-results/ui-screenshots',
  projects: [
    {
      name: 'desktop',
      use: {
        ...devices['Desktop Chrome'],
        // Must match uiReviewConfig.viewportSizes.desktop exactly.
        viewport: { width: 1920, height: 950 },
        // Headless Chromium exposes WebGPU only with this flag; the screenshot
        // set still runs CPU-first (RUNE_CPU_FIRST=only) for deterministic UI.
        launchOptions: { args: ['--enable-unsafe-webgpu'] },
      },
    },
    {
      name: 'mobile',
      use: {
        ...devices['Galaxy A55'],
        // Must match uiReviewConfig.viewportSizes.mobile exactly.
        viewport: { width: 412, height: 915 },
        launchOptions: { args: ['--enable-unsafe-webgpu'] },
      },
    },
  ],
});
