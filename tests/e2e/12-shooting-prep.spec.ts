import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import {
  createIdea,
  createPrepItem,
  grantIdea,
  idOf,
  routes,
  testLogin,
  uniqueUser,
} from './support/api';
import { gotoApp, ideaCard, mirror, waitForTextbox } from './support/ui';

// Tall viewport: the preparation card sits below the editor, the assets and
// the link import, while Rune scrolls inside the canvas.
test.use({ viewport: { width: 1440, height: 2200 } });

// F03 · Shootingvorbereitung (#21): the owner edits every list, the shopping
// list prints as PDF and a shared stand never carries costs.
test.describe.serial('Shootingvorbereitung', () => {
  test('bearbeitet die Listen, druckt den Einkauf und verbirgt Kosten beim Teilen', async ({
    browser,
    page,
  }) => {
    const owner = uniqueUser('prep');
    await testLogin(page.request, owner);
    const title = `Shooting ${randomUUID().slice(0, 8)}`;
    const idea = await createIdea(page.request, {
      title,
      body: 'Synthetische Vorbereitung.',
    });
    const ideaId = idOf(idea);
    await createPrepItem(page.request, ideaId, {
      kind: 'shopping',
      title: 'Sonnenblumen',
      note: 'Zwei Sträuße',
      quantity: 2,
      price_cents: 1250,
    });

    await gotoApp(page);
    await ideaCard(page, title).click();
    await expect(mirror(page)).toContainText('Shootingvorbereitung', { timeout: 20_000 });
    await expect(mirror(page)).toContainText('Sonnenblumen');
    await expect(mirror(page)).toContainText('12,50 €');

    // A new prop through the form.
    await page.getByRole('button', { name: 'Requisiten', exact: true }).click();
    await (await waitForTextbox(page, 'Bezeichnung')).fill('Holzstuhl');
    await page
      .getByRole('textbox', { name: 'Notiz', exact: true })
      .last()
      .fill('Für das Strandbild');
    await page.getByRole('button', { name: 'Hinzufügen', exact: true }).click();
    await expect(mirror(page)).toContainText('Holzstuhl');

    // The PDF action opens this URL; the request proves the document itself.
    await expect(
      page.getByRole('button', { name: 'Einkaufsliste als PDF', exact: true }),
    ).toBeVisible();
    const pdf = await page.request.get(routes.ideaShoppingPdf(ideaId));
    expect(pdf).toBeOK();
    expect(pdf.headers()['content-type']).toContain('application/pdf');
    expect((await pdf.body()).subarray(0, 5).toString()).toBe('%PDF-');

    // Shared stand: the reader sees the lists but no price and no controls.
    const reader = uniqueUser('prep-reader');
    const readerContext = await browser.newContext();
    try {
      await testLogin(readerContext.request, reader);
      await grantIdea(page.request, ideaId, reader.email);
      const readerPage = await readerContext.newPage();
      await gotoApp(readerPage);
      await readerPage.getByRole('button', { name: 'Mit mir geteilt' }).click();
      await ideaCard(readerPage, title).click();
      await expect(mirror(readerPage)).toContainText('Shootingvorbereitung', {
        timeout: 20_000,
      });
      await expect(mirror(readerPage)).toContainText('Sonnenblumen');
      await expect(mirror(readerPage)).not.toContainText('12,50');
      await expect(
        readerPage.getByRole('button', { name: 'Einkaufsliste als PDF', exact: true }),
      ).toHaveCount(0);
      await expect(
        readerPage.getByRole('button', { name: 'Hinzufügen', exact: true }),
      ).toHaveCount(0);
    } finally {
      await readerContext.close();
    }
  });
});
