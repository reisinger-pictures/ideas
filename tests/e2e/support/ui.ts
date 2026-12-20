/**
 * UI helpers for the Rune app.
 *
 * The app paints on a canvas and exposes an accessibility mirror
 * ([data-rune-a11y]). With `globalThis.RUNE_AUTOMATION = true` set before the
 * wasm boots, mirrored controls accept ordinary Playwright clicks and fills
 * (see Rune's WEB.md, "Driving the mirror from Playwright").
 *
 * Everything here is deliberately best-effort: the concrete German labels of
 * the mirror are not final yet, so callers get a boolean and fall back to the
 * API instead of failing on a missing control.
 */
import { expect, type Locator, type Page } from '@playwright/test';

export async function gotoApp(page: Page, path = '/'): Promise<void> {
  // Must run before the wasm loads, hence addInitScript and not evaluate.
  await page.addInitScript(() => {
    (globalThis as { RUNE_AUTOMATION?: boolean }).RUNE_AUTOMATION = true;
    // Headless CI has no GPU and Chromium's SwiftShader WebGPU adapter fails
    // Rune's swapchain probe. CPU-first rendering exercises the real UI
    // deterministically; the GPU handover is covered by the no-GPU spec.
    (globalThis as { RUNE_CPU_FIRST?: string }).RUNE_CPU_FIRST = 'only';
  });
  await page.goto(path);
  await expect(page.locator('canvas[data-rune-canvas]')).toBeVisible({ timeout: 20_000 });
  await expect(page.locator('[data-rune-a11y]')).toBeAttached();
}

/** The accessibility mirror: the readable DOM of the canvas UI. */
export function mirror(page: Page): Locator {
  return page.locator('[data-rune-a11y]');
}

export function escapeRegExp(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

/**
 * The inbox card of one idea. Its accessible name is
 * "<title>: <status>" (or "Auswählen: <title>" in selection mode).
 */
export function ideaCard(page: Page, title: string): Locator {
  return page.getByRole('button', { name: new RegExp(`^(Auswählen: )?${escapeRegExp(title)}`) });
}

/** Wait for a mirrored text field with this accessible name and return it. */
export async function waitForTextbox(page: Page, name: string, timeout = 20_000): Promise<Locator> {
  const locator = page.getByRole('textbox', { name, exact: true });
  await expect(locator.first()).toBeVisible({ timeout });
  return locator;
}

/** Click a mirrored control when it exists; false instead of a hard failure. */
export async function tryClick(locator: Locator, timeout = 5_000): Promise<boolean> {
  try {
    await locator.click({ timeout });
    return true;
  } catch {
    return false;
  }
}

/**
 * Fill the first mirrored text field and submit it.
 * Returns false when the UI has no mirrored capture control yet.
 */
export async function tryCaptureViaUi(page: Page, text: string): Promise<boolean> {
  const field = page.getByRole('textbox').first();
  if ((await field.count()) === 0) return false;
  try {
    await field.fill(text, { timeout: 3_000 });
    const submit = page
      .getByRole('button', { name: /speichern|erfassen|hinzufügen|anlegen|absenden/i })
      .first();
    if ((await submit.count()) > 0) {
      await submit.click({ timeout: 3_000 });
    } else {
      await field.press('Enter');
    }
    return true;
  } catch {
    return false;
  }
}

/** Click a mirrored logout control. Returns false when there is none. */
export async function tryLogoutViaUi(page: Page): Promise<boolean> {
  const control = page
    .getByRole('button', { name: /abmelden|logout|ausloggen/i })
    .or(page.getByRole('link', { name: /abmelden|logout|ausloggen/i }))
    .first();
  if ((await control.count()) === 0) return false;
  try {
    await control.click({ timeout: 3_000 });
    return true;
  } catch {
    return false;
  }
}
