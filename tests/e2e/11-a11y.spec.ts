import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import { createBoard, createIdea, testLogin, uniqueUser } from './support/api';
import { gotoApp, ideaCard, waitForTextbox } from './support/ui';

// The phone is the narrowest supported viewport; Rune lays out inside a canvas,
// so the DOM mirror is the only place where sizes and focus can be asserted.
const PHONE = { width: 390, height: 844 };
const LANDSCAPE = { width: 844, height: 390 };

/**
 * The accessible name of whatever holds keyboard focus. Rune keeps the
 * browser's focus on the canvas or a text field and points at the focused
 * control with aria-activedescendant, so both places are read.
 */
async function focusedName(page: import('@playwright/test').Page): Promise<string> {
  return page.evaluate(() => {
    const active = document.activeElement as HTMLElement | null;
    const canvas = document.querySelector('[data-rune-canvas]');
    const descendantId =
      active?.getAttribute('aria-activedescendant') ??
      canvas?.getAttribute('aria-activedescendant');
    const target = (descendantId ? document.getElementById(descendantId) : null) ?? active;
    if (!target || target === document.body || target === document.documentElement) return '';
    return (
      target.getAttribute('aria-label') ??
      target.textContent?.trim().slice(0, 40) ??
      target.tagName
    );
  });
}

test.describe.serial('Zugänglichkeit und mobile Bedienung', () => {
  test('die Kopfzeile bleibt im Hoch- und Querformat bedienbar', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-header'));
    await page.setViewportSize(PHONE);
    await gotoApp(page);

    const logout = page.getByRole('button', { name: 'Abmelden', exact: true });
    await expect(logout, 'logout is reachable on a phone').toBeVisible();
    for (const viewport of [PHONE, LANDSCAPE]) {
      await page.setViewportSize(viewport);
      await expect(logout).toBeVisible();
      const box = await logout.boundingBox();
      expect(box, 'the logout button has a box').not.toBeNull();
      expect(box!.x, 'logout starts inside the viewport').toBeGreaterThanOrEqual(0);
      expect(
        box!.x + box!.width,
        `logout ends inside the ${viewport.width}px viewport`,
      ).toBeLessThanOrEqual(viewport.width + 1);
    }
  });

  test('Tastaturfokus wandert durch die Erfassung und zurück', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-keys'));
    await gotoApp(page);

    const capture = await waitForTextbox(page, 'Neue Idee');
    await capture.focus();
    expect(await focusedName(page)).toBe('Neue Idee');
    await page.keyboard.press('Tab');
    const next = await focusedName(page);
    expect(next, 'Tab leaves the capture field').not.toBe('Neue Idee');
    expect(next, 'the next stop is a mirrored control').not.toBe('');
    await page.keyboard.press('Shift+Tab');
    expect(await focusedName(page), 'Shift+Tab returns to the capture field').toBe('Neue Idee');
  });

  test('Tastatur erreicht Inbox, Detail und Board', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-walk'));
    const suffix = randomUUID().slice(0, 8);
    const ideaTitle = `Tastatur-Idee ${suffix}`;
    const boardTitle = `Tastatur-Board ${suffix}`;
    await createIdea(page.request, { title: ideaTitle, body: 'Mit der Tastatur erreichbar.' });
    await createBoard(page.request, boardTitle);
    await gotoApp(page);
    await expect(ideaCard(page, ideaTitle)).toBeVisible();

    await test.step('Inbox: Tab führt durch die sichtbaren Bedienelemente', async () => {
      const search = await waitForTextbox(page, 'Suchen');
      await search.focus();
      await page.keyboard.press('Shift+Tab');
      const previous = await focusedName(page);
      expect(previous, 'Shift+Tab leaves the search field').not.toBe('Suchen');
      expect(previous, 'the previous stop is a mirrored control').not.toBe('');
      await page.keyboard.press('Tab');
      await expect(search).toBeFocused();
    });

    await test.step('Detail: öffnen, Tab, schließen und Fokus zurück', async () => {
      const card = ideaCard(page, ideaTitle);
      await card.focus();
      await page.keyboard.press('Enter');
      await expect.poll(() => focusedName(page), 'opening the editor focuses its title').toBe(
        'Titel',
      );
      await page.keyboard.press('Tab');
      expect(await focusedName(page), 'Tab leaves the title').not.toBe('Titel');

      const back = page.getByRole('button', { name: 'Zurück', exact: true });
      await back.focus();
      await page.keyboard.press('Enter');
      await expect(card).toBeVisible();
      await expect
        .poll(() => focusedName(page), 'closing the editor returns focus to the card')
        .toContain(ideaTitle);
    });

    await test.step('Board: öffnen, Tab, schließen und Fokus zurück', async () => {
      const boards = page.getByRole('button', { name: 'Moodboards öffnen', exact: true });
      await boards.focus();
      await page.keyboard.press('Enter');
      const board = page.getByRole('button', { name: boardTitle, exact: true });
      await expect(board).toBeVisible();
      await expect
        .poll(() => focusedName(page), 'opening the list moves focus into it')
        .toBe('Zurück');

      await board.focus();
      await page.keyboard.press('Enter');
      await expect
        .poll(() => focusedName(page), 'opening the editor focuses its title')
        .toBe('Moodboard-Titel');
      await page.keyboard.press('Tab');
      expect(await focusedName(page), 'Tab leaves the title').not.toBe('Moodboard-Titel');

      const back = page.getByRole('button', { name: 'Zurück', exact: true });
      await back.focus();
      await page.keyboard.press('Enter');
      await expect(board).toBeVisible();
      await expect
        .poll(() => focusedName(page), 'closing the editor returns focus to the board card')
        .toContain(boardTitle);
    });
  });

  test('Umlaute überstehen Erfassung, Suche und Detailansicht', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-umlaut'));
    await gotoApp(page);

    const title = `Übermütige Größe ${randomUUID().slice(0, 8)}`;
    const capture = await waitForTextbox(page, 'Neue Idee');
    await capture.fill(title);
    await page.getByRole('button', { name: 'Speichern', exact: true }).click();
    await expect(ideaCard(page, title)).toBeVisible();
    // The confirmation is a live region, so a reader hears it without
    // moving focus to it.
    await expect(
      page.locator('[role="status"]').filter({ hasText: 'Idee festgehalten.' }),
    ).toBeVisible();

    const search = await waitForTextbox(page, 'Suchen');
    await search.fill('Übermütige');
    await page.getByRole('button', { name: 'Suchen', exact: true }).click();
    await expect(ideaCard(page, title)).toBeVisible();

    await ideaCard(page, title).click();
    await expect(page.getByRole('textbox', { name: 'Titel', exact: true })).toHaveValue(title);
  });

  test('die Hauptaktionen haben große Touchziele', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-touch'));
    await page.setViewportSize(PHONE);
    await gotoApp(page);

    // WCAG 2.5.8: at least 24 by 24 CSS pixels.
    for (const name of ['Moodboards öffnen', 'Abmelden']) {
      const box = await page.getByRole('button', { name, exact: true }).boundingBox();
      expect(box, `${name} has a box`).not.toBeNull();
      expect(box!.height, `${name} is at least 24 px high`).toBeGreaterThanOrEqual(24);
      expect(box!.width, `${name} is at least 24 px wide`).toBeGreaterThanOrEqual(24);
    }
  });
});
