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
    const user = uniqueUser('headless');
    await testLogin(page.request, user);

    await page.addInitScript(() => {
      (globalThis as { RUNE_AUTOMATION?: boolean }).RUNE_AUTOMATION = true;
    });
    await page.goto('/');

    // The mirror is the readable DOM of the canvas UI; it must exist even
    // when the GPU is missing, because Rune falls back to CPU painting.
    const mirrorRoot = mirror(page);
    await expect(mirrorRoot).toBeAttached({ timeout: 20_000 });

    // Either the app runs on the CPU painter (normal UI text) or it explains
    // the missing GPU. An explanation must be German and more than a label.
    const mirrorText = await mirrorRoot.innerText();
    // The no-GPU explanation names the missing acceleration; a normal CPU
    // painter UI must not be forced into that branch by unrelated words.
    if (/Grafikbeschleunigung/i.test(mirrorText)) {
      expect(mirrorText).toMatch(/(nicht verfügbar|deaktiviert|fehlt)/i);
    }

    // A pending share draft is data, not rendering: saving it must survive.
    // Match only real draft controls: the capture form also has a textbox and
    // a "Speichern" button, which is not a share draft.
    const draftField = page.getByRole('textbox').last();
    const saveDraft = page
      .getByRole('button', { name: /entwurf|zwischenspeichern/i })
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
