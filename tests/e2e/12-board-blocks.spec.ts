import { randomUUID } from 'node:crypto';
import { expect, test, type Page } from '@playwright/test';
import {
  createBoard,
  createIdea,
  getBoard,
  idOf,
  setBoardContent,
  testLogin,
  uniqueUser,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';
import { gotoApp, mirror } from './support/ui';

// The whole editor has to be on screen: Rune scrolls inside the canvas and
// the DOM mirror does not scroll with it.
test.use({ viewport: { width: 1440, height: 2600 } });

/**
 * Drops one synthetic JPEG on the app, the way Finder hands files to a
 * browser: a `DataTransfer` with a `File`, no filesystem path.
 */
async function dropImage(page: Page, name = 'wiese.jpg'): Promise<void> {
  const dataTransfer = await page.evaluateHandle(async (fileName) => {
    const transfer = new DataTransfer();
    const canvas = document.createElement('canvas');
    canvas.width = 320;
    canvas.height = 240;
    const ctx = canvas.getContext('2d');
    if (!ctx) throw new Error('canvas 2d context is missing');
    ctx.fillStyle = '#7a9b76';
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    ctx.fillStyle = '#e8e4d8';
    ctx.fillRect(40, 40, 120, 80);
    const blob = await new Promise<Blob>((resolve) => {
      canvas.toBlob((result) => resolve(result as Blob), 'image/jpeg', 0.9);
    });
    transfer.items.add(new File([blob], fileName, { type: 'image/jpeg' }));
    return transfer;
  }, name);
  await page.dispatchEvent('body', 'drop', { dataTransfer });
}

/** Opens the boards list and one board by its title. */
async function openBoard(page: Page, title: string): Promise<void> {
  await gotoApp(page);
  await page.getByRole('button', { name: 'Moodboards', exact: true }).click();
  await page.getByRole('button', { name: title, exact: true }).click();
  await expect(mirror(page)).toContainText('Moodboard bearbeiten');
}

test.describe.serial('Moodboard-Blöcke', () => {
  test('eine eingeworfene Datei wird zum Bildblock und wechselt die Darstellung', async ({
    page,
  }) => {
    const owner = uniqueUser('board-drop');
    await testLogin(page.request, owner);
    const suffix = randomUUID().slice(0, 8);
    const ideaTitle = `Wiese ${suffix}`;
    const idea = await createIdea(page.request, {
      title: ideaTitle,
      body: 'Synthetische Wiese für den Drag-and-Drop-Test.',
    });
    const boardTitle = `Blöcke ${suffix}`;
    const board = await createBoard(page.request, boardTitle, idOf(idea));

    await openBoard(page, boardTitle);

    // A file dropped from the desktop (no path, just a File) becomes an image
    // block of the open section.
    await dropImage(page);
    const caption = page.getByRole('textbox', { name: 'Bildunterschrift', exact: true });
    await expect(caption).toHaveValue('wiese.jpg', { timeout: 20_000 });

    // The display chips switch what the block shows.
    await page.getByRole('button', { name: 'Darstellung: Nur Text', exact: true }).click();
    await page.getByRole('button', { name: 'Speichern', exact: true }).click();
    await expect(page.getByText(/Gespeichert\./).first()).toBeVisible();

    const saved = await getBoard(page.request, String(board.id));
    const blocks = ((saved.sections?.[0]?.blocks ?? []) as { kind?: string; display?: string }[]);
    const image = blocks.find((block) => block.kind === 'image');
    expect(image, 'the dropped file is stored as an image block').toBeTruthy();
    expect(image?.display, 'the display choice reached the server').toBe('text');
  });

  test('eine volle Galerie nennt die Grenze und deaktiviert die Auswahl', async ({ page }) => {
    ensureFixtures();
    const owner = uniqueUser('board-gallery');
    await testLogin(page.request, owner);
    const suffix = randomUUID().slice(0, 8);
    const ideaTitle = `Material ${suffix}`;
    const idea = await createIdea(page.request, {
      title: ideaTitle,
      body: 'Synthetisches Material für die Galerie.',
    });
    const uploaded = await uploadAsset(page.request, idOf(idea), fixtures.normal);
    const assetID = String((uploaded.asset ?? uploaded).id);
    // A second unmarked picture gives the picker its image strip (a red one
    // would be filtered out).
    await uploadAsset(page.request, idOf(idea), fixtures.normal2);
    const boardTitle = `Galerie ${suffix}`;
    const board = await createBoard(page.request, boardTitle, idOf(idea));
    // Four pictures fill the gallery; the ids repeat because only the limit
    // matters here.
    await setBoardContent(page.request, String(board.id), [
      {
        title: 'Kapitel',
        kind: 'gallery',
        blocks: [
          {
            kind: 'gallery',
            display: 'gallery',
            asset_ids: [assetID, assetID, assetID, assetID],
          },
        ],
      },
    ]);

    await openBoard(page, boardTitle);
    await page.getByRole('button', { name: 'Bild für Block 1 in Bereich 1 wählen', exact: true }).click();
    await expect(mirror(page)).toContainText('Galerie: 4 von 4 Bildern – voll.');
    const pick = page.getByRole('button', { name: `Bild 1 von ${ideaTitle} verwenden`, exact: true });
    await expect(pick).toHaveAttribute('aria-disabled', 'true');

    // Detaching the target makes the picker usable again.
    await page
      .getByRole('button', { name: 'Bild stattdessen als neuen Block anhängen', exact: true })
      .click();
    await expect(pick).not.toHaveAttribute('aria-disabled', 'true');
  });

  test('der Linkblock meldet Status und einen abgelehnten Abruf', async ({ page }) => {
    const owner = uniqueUser('board-link');
    await testLogin(page.request, owner);
    const suffix = randomUUID().slice(0, 8);
    const idea = await createIdea(page.request, {
      title: `Link ${suffix}`,
      body: 'Synthetische Idee für den Linkblock.',
    });
    const boardTitle = `Linkblock ${suffix}`;
    await createBoard(page.request, boardTitle, idOf(idea));

    await openBoard(page, boardTitle);
    await page.getByRole('button', { name: 'Linkblock zu Bereich 1 hinzufügen', exact: true }).click();
    await page.getByRole('textbox', { name: 'Link', exact: true }).fill('http://127.0.0.1:8081/');
    // The accessible name starts with the visible label and names the block.
    const fetchButton = page.getByRole('button', { name: /^Link abrufen – Block 1, Bereich 1$/ });
    await fetchButton.click();
    // The importer refuses loopback targets; the source error reaches the UI.
    await expect(mirror(page)).toContainText('Der Link darf nicht abgerufen werden.', {
      timeout: 40_000,
    });
  });
});
