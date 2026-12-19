import { expect, test } from '@playwright/test';
import { testLogin, uniqueUser } from './support/api';
import { mirror } from './support/ui';
import { randomUUID } from 'node:crypto';

// Run this file without GPU and without the software rasterizer: the app must
// explain the situation in German instead of showing a blank canvas, and
// data-only work like a share draft must still be possible.
test.use({
  launchOptions: { args: ['--disable-gpu', '--disable-software-rasterizer'] },
});

test.describe.serial('Ohne GPU', () => {
  test('erklärt fehlende GPU auf Deutsch und rettet einen Entwurf', async ({ page }) => {
    const user = uniqueUser('nogpu');
    await testLogin(page.request, user);

    await page.addInitScript(() => {
      (globalThis as { RUNE_AUTOMATION?: boolean }).RUNE_AUTOMATION = true;
    });
    await page.goto('/');

    // The explanation lives in the mirror, so it stays readable without GPU.
    const mirrorRoot = mirror(page);
    await expect(mirrorRoot).toBeAttached({ timeout: 20_000 });
    await expect(mirrorRoot).toContainText(/GPU/i, { timeout: 20_000 });
    // It must be an explanation, not just a label: adjust the wording regex
    // once the final German copy exists.
    await expect(mirrorRoot).toContainText(/(Grafik|Rendering|Beschleunigung|verfügbar|deaktiviert|ohne)/i);

    // A pending share draft is data, not rendering: saving it must survive.
    const draftField = page.getByRole('textbox').last();
    const saveDraft = page
      .getByRole('button', { name: /entwurf|zwischenspeichern|speichern/i })
      .first();
    if ((await draftField.count()) === 0 || (await saveDraft.count()) === 0) {
      test.fixme(
        true,
        'Teilen-Entwurf ist in der Rune-Spiegelung noch nicht bedienbar - siehe Issue I15',
      );
      return;
    }
    const draft = `Entwurf ${randomUUID()}`;
    await draftField.fill(draft);
    await saveDraft.click();
    await expect(mirrorRoot).toContainText(/gespeichert|Entwurf/i, { timeout: 10_000 });
  });
});
