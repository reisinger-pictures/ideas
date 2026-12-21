/**
 * Screenshot walk of the main use cases for the design review.
 *
 * Only runs with E2E_SHOTS=1, so the regular CI suite skips it. Every image
 * goes to .ux-review/shots/ (untracked) and uses synthetic fixtures only.
 */
import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test } from '@playwright/test';
import {
  createBoard,
  createIdea,
  grantIdea,
  idOf,
  me,
  testLogin,
  uniqueUser,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';
import { gotoApp } from './support/ui';

const shots = process.env.UX_SHOTS_DIR ?? path.resolve(__dirname, '../../.ux-review/shots');
test.skip(!process.env.E2E_SHOTS, 'screenshot walk only with E2E_SHOTS=1');

async function shoot(page: import('@playwright/test').Page, name: string): Promise<void> {
  mkdirSync(shots, { recursive: true });
  // Give the canvas a moment to settle after the last action.
  await page.waitForTimeout(800);
  await page.screenshot({ path: path.join(shots, `${name}.png`), fullPage: false });
}

const titles = [
  'Nebelwald im Morgenlicht',
  'Spiegelungen auf nassem Asphalt',
  'Warmes Fensterlicht im Atelier',
  'Ruhiger Bergsee',
  'Schatten auf einer Betonwand',
  'Minimalistische Küste',
];

test.describe.serial('Screenshots der Hauptfälle', () => {
  test.beforeAll(() => ensureFixtures());

  test('Sammlung, Detail, Boards, geteilte Inhalte, Dunkelmodus und Telefon', async ({
    browser,
  }) => {
    const owner = uniqueUser('shots-owner');
    const reader = uniqueUser('shots-reader');
    const context = await browser.newContext();
    const page = await context.newPage();
    try {
      await testLogin(context.request, owner);
      for (const [i, title] of titles.entries()) {
        const idea = await createIdea(context.request, { title, body: `Notiz ${i + 1}: Licht, Ort und Stimmung festhalten.` });
        if (i < 4) await uploadAsset(context.request, idOf(idea), fixtures.normal);
      }
      await createBoard(context.request, 'Moodboard Küste');

      await test.step('Sammlung', async () => {
        await gotoApp(page);
        await shoot(page, '01-sammlung');
      });

      await test.step('Detail einer Idee', async () => {
        await page.getByRole('button', { name: /^Nebelwald im Morgenlicht/ }).first().click();
        await expect(page.getByPlaceholder('Titel der Idee')).toBeVisible();
        await shoot(page, '02-detail');
      });

      await test.step('Moodboards', async () => {
        await page.getByRole('button', { name: 'Zurück', exact: true }).click();
        await page.getByRole('button', { name: 'Moodboards', exact: true }).click();
        await shoot(page, '03-moodboards');
        await page.getByRole('button', { name: 'Moodboard Küste', exact: true }).click();
        await shoot(page, '04-moodboard-editor');
        await page.getByRole('button', { name: 'Zurück', exact: true }).click();
      });

      await test.step('Geteilte Inhalte', async () => {
        // Grant one idea to a second account and look at it from there. The
        // reader has to exist (log in once) before it can be granted.
        const readerContext = await browser.newContext();
        const readerPage = await readerContext.newPage();
        try {
          await testLogin(readerContext.request, reader);
          const shared = await createIdea(context.request, {
            title: 'Geteilte Idee',
            body: 'Nur lesbar für das zweite Konto.',
          });
          await grantIdea(context.request, idOf(shared), reader.email);
          await gotoApp(readerPage);
          await readerPage.getByRole('button', { name: 'Mit mir geteilt', exact: true }).click();
          await shoot(readerPage, '05-mit-mir-geteilt');
          await readerPage.getByRole('button', { name: /^Geteilte Idee/ }).first().click();
          await shoot(readerPage, '06-geteilt-detail');
        } finally {
          await readerContext.close();
        }
      });

      await test.step('Abgemeldet', async () => {
        const anon = await browser.newContext();
        const anonPage = await anon.newPage();
        try {
          await gotoApp(anonPage);
          await shoot(anonPage, '07-anmeldung');
        } finally {
          await anon.close();
        }
      });

      await test.step('Dunkelmodus', async () => {
        const darkContext = await browser.newContext({ colorScheme: 'dark' });
        const darkPage = await darkContext.newPage();
        try {
          await testLogin(darkContext.request, owner);
          await gotoApp(darkPage);
          await shoot(darkPage, '08-sammlung-dunkel');
        } finally {
          await darkContext.close();
        }
      });

      await test.step('Telefon', async () => {
        const phone = await browser.newContext({ viewport: { width: 390, height: 844 } });
        const phonePage = await phone.newPage();
        try {
          await testLogin(phone.request, owner);
          await gotoApp(phonePage);
          await shoot(phonePage, '09-sammlung-telefon');
          await phonePage.getByRole('button', { name: /^Nebelwald im Morgenlicht/ }).first().click();
          await shoot(phonePage, '10-detail-telefon');
        } finally {
          await phone.close();
        }
      });

      // Keep the identity helper used, even if a step above changes.
      expect((await me(context.request)).body.user.email).toBe(owner.email);
    } finally {
      await context.close();
    }
  });
});
