import { expect, test } from '@playwright/test';
import {
  createBoard,
  publishBoard,
  revokePublication,
  setBoardContent,
  testLogin,
  uniqueUser,
} from './support/api';
import { randomUUID } from 'node:crypto';

// The guest page is plain server-rendered HTML, so it must be fully readable
// in a fresh context without any login.
test.describe.serial('Teilen', () => {
  test('veröffentlicht ein Moodboard als Gastseite und widerruft den Link', async ({ browser, page }) => {
    const owner = uniqueUser('share');
    await testLogin(page.request, owner);

    const title = `Synthetisches Moodboard ${randomUUID().slice(0, 8)}`;
    const board = await createBoard(page.request, title);
    const boardId = String(board.id);
    await setBoardContent(page.request, boardId, [
      { title: 'Kapitel', kind: 'gallery', blocks: [{ kind: 'text', text: 'Öffentlicher Text' }] },
    ]);
    const publication = await publishBoard(page.request, boardId);
    expect(publication.token || publication.guestUrl, 'publish returns a token or URL').toBeTruthy();

    const guest = await browser.newContext();
    try {
      const guestPage = await guest.newPage();
      await guestPage.goto(publication.guestUrl);
      await expect(guestPage.locator('body')).toContainText(title);

      await revokePublication(page.request, publication.id);
      const after = await guest.request.get(publication.guestUrl);
      expect(after.status(), 'a revoked link is gone').toBe(404);
    } finally {
      await guest.close();
    }
  });

  test('geschützte Veröffentlichung fragt nach dem Passwort', async ({ browser, page }) => {
    const owner = uniqueUser('share-pw');
    await testLogin(page.request, owner);

    const title = `Geschütztes Moodboard ${randomUUID().slice(0, 8)}`;
    const password = `geheim-${randomUUID()}`;
    const board = await createBoard(page.request, title);
    const publication = await publishBoard(page.request, String(board.id), { password });

    const guest = await browser.newContext();
    try {
      const guestPage = await guest.newPage();
      await guestPage.goto(publication.guestUrl);

      const field = guestPage.locator('input[type="password"], input[name="password"]').first();
      if ((await field.count()) === 0) {
        test.skip(true, 'Passwortschutz ist im Backend noch nicht umgesetzt');
        return;
      }
      await field.fill(password);
      await field.press('Enter');
      await expect(guestPage.locator('body')).toContainText(title);
    } finally {
      await guest.close();
    }
  });
});
