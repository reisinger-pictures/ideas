import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import {
  createIdea,
  idOf,
  routes,
  testLogin,
  uniqueUser,
  unwrap,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';
import { gotoApp, ideaCard, mirror } from './support/ui';

// Tall viewport: the notes card of an asset sits below the dictation card and
// Rune scrolls inside the canvas while the DOM mirror stays in place.
test.use({ viewport: { width: 1440, height: 2200 } });

// One notes card per asset: the four comment fields are editable and survive a
// reload. A real dictation needs a microphone (not available headless), and the
// transcript target is chosen by the app itself (first image, else the first
// non-audio asset) -- there are no mirrored target chips to switch it.
test.describe.serial('Notizen je Datei', () => {
  test.beforeAll(() => ensureFixtures());

  test('bearbeitet die Notizkarte einer Datei und lädt sie erneut', async ({ page }) => {
    const owner = uniqueUser('notes');
    await testLogin(page.request, owner);

    const title = `Notiz-Idee ${randomUUID().slice(0, 8)}`;
    const idea = await createIdea(page.request, {
      title,
      body: 'Synthetische Idee mit einer Datei.',
    });
    const ideaId = idOf(idea);
    const asset = unwrap(await uploadAsset(page.request, ideaId, fixtures.normal), 'asset');
    const assetId = idOf(asset);

    // The raw comment field is the only single-line "Notiz" input; the idea
    // body is a multi-line textarea with the same label.
    const rawNote = page.locator('input[aria-label="Notiz"]');
    await gotoApp(page);
    await ideaCard(page, title).click();
    await expect(rawNote).toBeVisible({ timeout: 20_000 });

    // The dictation card belongs to the owner view. It is only checked for its
    // idle state: recording needs a microphone, which headless CI does not have.
    await expect(page.getByText('Diktat').first()).toBeVisible();
    await expect(page.getByRole('button', { name: 'Aufnehmen', exact: true })).toBeVisible();

    const note = `Notiz ${randomUUID()}`;
    await rawNote.fill(note);
    await page.getByRole('textbox', { name: 'Übernehmen', exact: true }).fill('Übernehmen');
    await page.getByRole('textbox', { name: 'Ändern', exact: true }).fill('Ändern');
    await page.getByRole('textbox', { name: 'Vermeiden', exact: true }).fill('Vermeiden');

    // The back action asks before an unsaved file note is dropped.
    await page.getByRole('button', { name: 'Zurück', exact: true }).click();
    await expect(mirror(page)).toContainText('Ungespeicherte Tags oder Notizen.');
    await page.getByRole('button', { name: 'Weiter bearbeiten', exact: true }).click();
    await expect(rawNote).toHaveValue(note);

    await page.getByRole('button', { name: 'Notizen speichern', exact: true }).click();
    await expect(page.getByText(/Gespeichert\./).first()).toBeVisible();

    const detail = await page.request.get(routes.idea(ideaId));
    expect(detail).toBeOK();
    const body = (await detail.json()) as {
      comments?: Record<string, Record<string, string>>;
    };
    expect(body.comments?.[assetId]?.raw).toBe(note);
    expect(body.comments?.[assetId]?.avoid).toBe('Vermeiden');

    // Reload loses the in-memory route; the card is opened again from the inbox.
    await page.reload();
    await expect(page.locator('canvas[data-rune-canvas]')).toBeVisible();
    await ideaCard(page, title).click();
    await expect(rawNote).toBeVisible({ timeout: 20_000 });
    await expect(rawNote).toHaveValue(note);
  });
});
