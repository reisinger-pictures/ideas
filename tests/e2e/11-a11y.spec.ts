import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import { createBoard, createIdea, testLogin, uniqueUser } from './support/api';
import { gotoApp, ideaCard, mirror, waitForTextbox } from './support/ui';

// The phone is the narrowest supported viewport; Rune lays out inside a canvas,
// so the DOM mirror is the only place where sizes and focus can be asserted.
const PHONE = { width: 390, height: 844 };
const LANDSCAPE = { width: 844, height: 390 };

interface FocusedControl {
  role: string;
  name: string;
  placeholder: string;
}

/**
 * What Rune says about the focused control. Rune keeps the browser's focus on
 * the canvas or the editable field and points at the focused control with
 * aria-activedescendant. A focused text field's name lives on the field
 * itself, so the canvas proxy often carries only its role and placeholder.
 */
async function focusedControl(
  page: import('@playwright/test').Page,
): Promise<FocusedControl> {
  return page.evaluate(() => {
    const active = document.activeElement as HTMLElement | null;
    const canvas = document.querySelector('[data-rune-canvas]');
    const descendantId =
      active?.getAttribute('aria-activedescendant') ??
      canvas?.getAttribute('aria-activedescendant');
    const target = (descendantId ? document.getElementById(descendantId) : null) ?? active;
    if (!target || target === document.body || target === document.documentElement) {
      return { role: '', name: '', placeholder: '' };
    }
    return {
      role: target.getAttribute('role') ?? '',
      name: target.getAttribute('aria-label') ?? '',
      placeholder:
        target.getAttribute('aria-placeholder') ??
        target.getAttribute('placeholder') ??
        '',
    };
  });
}

/** A readable stand-in for the focused control, whichever of its parts is set. */
async function focusedName(page: import('@playwright/test').Page): Promise<string> {
  const control = await focusedControl(page);
  return control.name || control.placeholder || control.role;
}

test.describe.serial('Zugänglichkeit und mobile Bedienung', () => {
  test('die Kopfzeile bleibt im Hoch- und Querformat bedienbar', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-header'));
    await page.setViewportSize(PHONE);
    await gotoApp(page);

    // Logout lives behind the account avatar now: open it first.
    await page.getByRole('button', { name: /^Konto / }).click();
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

    await test.step('Detail: per Tastatur öffnen und schließen', async () => {
      const card = ideaCard(page, ideaTitle);
      await card.focus();
      await page.keyboard.press('Enter');
      // Where focus lands after opening is asserted in the Rune tests
      // (rt.focused_key): the DOM mirror does not reliably carry the focused
      // field's name. Here only the keyboard path itself is checked.
      await expect(
        mirror(page).getByRole('textbox', { name: 'Titel', exact: true }),
      ).toBeVisible();

      const back = page.getByRole('button', { name: 'Zurück', exact: true });
      await back.focus();
      await page.keyboard.press('Enter');
      // The mirror can hold a second copy of the card while focus moves back:
      // one visible card is all this step claims.
      await expect(card.first()).toBeVisible();
    });

    await test.step('Board: per Tastatur öffnen und schließen', async () => {
      const boards = page.getByRole('button', { name: 'Moodboards', exact: true });
      await boards.focus();
      await page.keyboard.press('Enter');
      const board = page.getByRole('button', { name: boardTitle, exact: true });
      await expect(board).toBeVisible();

      await board.focus();
      await page.keyboard.press('Enter');
      await expect(
        mirror(page).getByRole('textbox', { name: 'Moodboard-Titel', exact: true }),
      ).toBeVisible();

      const back = page.getByRole('button', { name: 'Zurück', exact: true });
      await back.focus();
      await page.keyboard.press('Enter');
      // Same as the detail step: a second mirrored copy may exist briefly.
      await expect(board.first()).toBeVisible();
    });
  });

  test('Umlaute überstehen Erfassung, Suche und Detailansicht', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-umlaut'));
    await gotoApp(page);

    const title = `Übermütige Größe ${randomUUID().slice(0, 8)}`;
    const capture = await waitForTextbox(page, 'Neue Idee');
    await capture.fill(title);
    await page.getByRole('button', { name: 'Festhalten', exact: true }).click();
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
    // Opening the idea focuses its title; while it is focused Rune's hidden
    // edit buffer outside the mirror repeats the name, so the mirror is queried.
    await expect(
      mirror(page).getByRole('textbox', { name: 'Titel', exact: true }),
    ).toHaveValue(title);
  });

  test('die Hauptaktionen haben große Touchziele', async ({ page }) => {
    await testLogin(page.request, uniqueUser('a11y-touch'));
    await page.setViewportSize(PHONE);
    await gotoApp(page);

    // WCAG 2.5.8: at least 24 by 24 CSS pixels.
    await page.getByRole('button', { name: /^Konto / }).click();
    for (const name of ['Moodboards', 'Abmelden']) {
      const box = await page.getByRole('button', { name, exact: true }).boundingBox();
      expect(box, `${name} has a box`).not.toBeNull();
      expect(box!.height, `${name} is at least 24 px high`).toBeGreaterThanOrEqual(24);
      expect(box!.width, `${name} is at least 24 px wide`).toBeGreaterThanOrEqual(24);
    }
  });
});
