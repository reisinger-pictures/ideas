import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import {
  approveYellow,
  approveYellowRaw,
  createBoard,
  createIdea,
  expectDenied,
  grantIdea,
  idOf,
  publishBoard,
  publishBoardRaw,
  routes,
  setBoardContent,
  testLogin,
  uniqueUser,
  unwrap,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';

// A yellow mark means "anonymized preview, but the owner must approve it".
// The owner-side approval has no mirrored control yet, so the spec drives the
// documented approval endpoint and checks what reader and guest can see.
test.describe.serial('Gelb-Markierung und Freigabe', () => {
  test.beforeAll(() => ensureFixtures());

  test('gelbes Bild bleibt bis zur Freigabe verborgen, rot bleibt gesperrt', async ({
    browser,
    page,
    request,
  }) => {
    const owner = uniqueUser('yellow-owner');
    const reader = uniqueUser('yellow-reader');
    await testLogin(page.request, owner);
    const readerContext = await browser.newContext();
    try {
      await testLogin(readerContext.request, reader);

      const idea = await createIdea(page.request, {
        title: 'Gelbes Bild',
        body: 'Synthetisches gelb markiertes Testbild.',
      });
      const ideaId = idOf(idea);

      const yellow = unwrap(await uploadAsset(page.request, ideaId, fixtures.yellow), 'asset');
      const yellowId = idOf(yellow);
      expect(yellow.yellow, 'the -Gelb file name marks the asset yellow').toBe(true);

      const red = unwrap(await uploadAsset(page.request, ideaId, fixtures.red), 'asset');
      const redId = idOf(red);
      expect(red.red, 'the -Rot file name marks the asset red').toBe(true);

      await grantIdea(page.request, ideaId, reader.email);

      const board = await createBoard(page.request, `Gelbes Board ${randomUUID().slice(0, 8)}`);
      await setBoardContent(page.request, String(board.id), [
        { title: 'Galerie', blocks: [{ kind: 'image', asset_id: yellowId }] },
      ]);

      await test.step('vor der Freigabe: Leser und Veröffentlichung sehen nichts', async () => {
        expect(
          await page.request.get(routes.assetPreview(yellowId)),
          'the owner always sees the preview',
        ).toBeOK();
        expectDenied(
          await readerContext.request.get(routes.assetPreview(yellowId)),
          'unapproved yellow preview for a reader',
        );

        const detail = await readerContext.request.get(routes.idea(ideaId));
        expect(detail).toBeOK();
        const body = (await detail.json()) as { assets?: { id?: string }[] };
        expect(
          (body.assets ?? []).map((entry) => entry.id),
          'an unapproved yellow asset is not listed for the reader',
        ).not.toContain(yellowId);

        const publish = await publishBoardRaw(page.request, String(board.id));
        expect(publish.status(), 'an unapproved yellow image blocks publishing').toBe(409);
        expect(JSON.stringify(await publish.json())).toContain('yellow');
      });

      await test.step('nach der Freigabe: Leser und Gastseite sehen das Bild', async () => {
        const approved = unwrap(await approveYellow(page.request, yellowId), 'asset');
        expect(approved.yellow_approved).toBe(true);

        const preview = await readerContext.request.get(routes.assetPreview(yellowId));
        expect(preview, 'the approved preview reaches the reader').toBeOK();

        const detail = await readerContext.request.get(routes.idea(ideaId));
        expect(detail).toBeOK();
        const body = (await detail.json()) as { assets?: { id?: string }[] };
        expect(
          (body.assets ?? []).map((entry) => entry.id),
          'the approved asset is listed for the reader',
        ).toContain(yellowId);

        const publication = await publishBoard(page.request, String(board.id));
        expect(publication.token, 'publish exposes a share token').toBeTruthy();
        const media = await request.get(routes.guestMedia(publication.token, yellowId));
        expect(media, 'the guest media link serves the approved image').toBeOK();
      });

      await test.step('rot bleibt gesperrt', async () => {
        expect(
          await page.request.get(routes.assetPreview(redId)),
          'the owner still sees the red preview',
        ).toBeOK();
        const approveRed = await approveYellowRaw(page.request, redId);
        expect(approveRed.status(), 'a red asset cannot be approved').toBe(422);
        expectDenied(
          await readerContext.request.get(routes.assetPreview(redId)),
          'red preview for a reader',
        );

        const redBoard = await createBoard(page.request, `Rotes Board ${randomUUID().slice(0, 8)}`);
        await setBoardContent(page.request, String(redBoard.id), [
          { title: 'Galerie', blocks: [{ kind: 'image', asset_id: redId }] },
        ]);
        const publish = await publishBoardRaw(page.request, String(redBoard.id));
        expect(publish.status(), 'a red image blocks publishing').toBe(409);
        expect(JSON.stringify(await publish.json())).toContain('red');
      });
    } finally {
      await readerContext.close();
    }
  });
});
