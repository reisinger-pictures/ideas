import { expect, test } from '@playwright/test';
import {
  createBoard,
  createIdea,
  expectDenied,
  idOf,
  publishBoard,
  publishBoardRaw,
  publicationFrom,
  routes,
  setBoardContent,
  testLogin,
  uniqueUser,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';
import { randomUUID } from 'node:crypto';

// A red-marked image ("-Rot" in the name or a red XMP label) must never reach
// a published stand, public media or an export. The owner preview stays.
test.describe.serial('Datenschutz-Markierungen', () => {
  test.beforeAll(() => ensureFixtures());

  test('rotes Bild bleibt privat, Eigentümervorschau funktioniert', async ({ page, request }) => {
    const owner = uniqueUser('privacy');
    await testLogin(page.request, owner);

    const idea = await createIdea(page.request, {
      title: 'Rotes Bild',
      body: 'Synthetisches rotes Testbild',
    });
    const ideaId = idOf(idea);
    const asset = await uploadAsset(page.request, ideaId, fixtures.red);
    const assetId = idOf(asset);

    // The metadata may or may not be exposed; if it is, the flag must be set.
    if (asset.red !== undefined) {
      expect(asset.red, 'the -Rot file name marks the asset red').toBe(true);
    }

    await test.step('Eigentümervorschau funktioniert weiter', async () => {
      const preview = await page.request.get(routes.assetPreview(assetId));
      expect(preview).toBeOK();
      expect(preview.headers()['content-type'] ?? '').toMatch(/^image\//);
    });

    // A clean publication gives us a valid token for the public media check.
    const cleanBoard = await createBoard(page.request, `Sauberes Board ${randomUUID().slice(0, 8)}`);
    await setBoardContent(page.request, String(cleanBoard.id), [
      { blocks: [{ kind: 'text', text: 'Sauberer Inhalt' }] },
    ]);
    const cleanPublication = await publishBoard(page.request, String(cleanBoard.id));
    expect(cleanPublication.token, 'publish exposes a share token').toBeTruthy();

    await test.step('rotes Asset ist keine öffentliche Ressource', async () => {
      // `request` has no session cookie: this is what a guest sees.
      const publicMedia = await request.get(routes.guestMedia(cleanPublication.token, assetId));
      expectDenied(publicMedia, 'red asset as public media');
    });

    await test.step('rotes Asset erscheint in keinem geteilten Stand', async () => {
      const redBoard = await createBoard(page.request, `Rotes Board ${randomUUID().slice(0, 8)}`);
      await setBoardContent(page.request, String(redBoard.id), [
        { blocks: [{ kind: 'image', asset_id: assetId }] },
      ]);
      const publish = await publishBoardRaw(page.request, String(redBoard.id));
      if (publish.ok()) {
        // If the server does not reject the publication outright, the red
        // asset must at least be absent from the stand and its media.
        const redPublication = publicationFrom(await publish.json());
        const html = await (await request.get(redPublication.guestUrl)).text();
        expect(html, 'red asset id in the published HTML').not.toContain(assetId);
        const media = await request.get(routes.guestMedia(redPublication.token, assetId));
        expectDenied(media, 'red asset media of a published stand');
      } else {
        expect([400, 403, 409, 422], 'publishing a red asset is rejected').toContain(publish.status());
      }
    });
  });
});
