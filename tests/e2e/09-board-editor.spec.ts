import { randomUUID } from 'node:crypto';
import { expect, test } from '@playwright/test';
import { createIdea, getBoard, listBoards, testLogin, uniqueUser } from './support/api';
import { gotoApp, ideaCard, mirror, waitForTextbox } from './support/ui';

// The app keeps its route in memory, so every view is reached by clicking the
// mirrored canvas controls. A tall viewport keeps the whole editor on screen:
// Rune scrolls inside the canvas and the DOM mirror does not scroll with it.
test.use({ viewport: { width: 1440, height: 2600 } });

test.describe.serial('Moodboard-Editor', () => {
  test('bearbeitet ein Moodboard und erzeugt eines aus einer Mehrfachauswahl', async ({
    page,
  }) => {
    const owner = uniqueUser('board-ui');
    await testLogin(page.request, owner);

    const suffix = randomUUID().slice(0, 8);
    const firstTitle = `Erste Idee ${suffix}`;
    const secondTitle = `Zweite Idee ${suffix}`;
    await createIdea(page.request, { title: firstTitle, body: 'Synthetischer Text eins.' });
    await createIdea(page.request, { title: secondTitle, body: 'Synthetischer Text zwei.' });

    await gotoApp(page);

    // While a text field is focused, Rune's input bridge keeps a hidden edit
    // buffer outside the mirror under the same aria-label, so a page-wide role
    // query matches two textboxes. The mirror input is the control this test
    // drives.
    const boardTitle = () =>
      mirror(page).getByRole('textbox', { name: 'Moodboard-Titel', exact: true });

    const renamed = `Umgebautes Moodboard ${suffix}`;
    await test.step('Moodboard aus einer Idee anlegen und bearbeiten', async () => {
      await ideaCard(page, firstTitle).click();
      await waitForTextbox(page, 'Titel');
      await page.getByRole('button', { name: 'Ins Moodboard', exact: true }).click();
      await expect(mirror(page)).toContainText('Moodboard bearbeiten');

      const title = boardTitle();
      await expect(title).toHaveValue(firstTitle);
      await title.fill(renamed);
      await page.getByRole('button', { name: 'Bildpaare', exact: true }).click();

      // Two text blocks in the first section, then reorder them.
      const addText = page.getByRole('button', {
        name: 'Textblock zu Bereich 1 hinzufügen',
        exact: true,
      });
      const blockTexts = page.getByRole('textbox', { name: 'Text', exact: true });
      await addText.click();
      await expect(blockTexts).toHaveCount(1);
      await addText.click();
      await expect(blockTexts).toHaveCount(2);
      await blockTexts.nth(0).fill('Erster Textblock');
      await blockTexts.nth(1).fill('Zweiter Textblock');
      await page.getByRole('button', { name: 'Block 2 nach oben', exact: true }).click();

      const save = page.getByRole('button', { name: 'Speichern', exact: true });
      await expect(save).not.toHaveAttribute('aria-disabled', 'true');
      await save.click();
      await expect(page.getByText(/Gespeichert\./).first()).toBeVisible();
    });

    await test.step('die API hat Titel, Vorlage und Reihenfolge übernommen', async () => {
      const listed = (await listBoards(page.request)).find((board) => board.title === renamed);
      expect(listed, 'the saved board is listed under its new title').toBeTruthy();
      const saved = await getBoard(page.request, String(listed?.id));
      expect(saved.template).toBe('pairs');
      const blocks = ((saved.sections?.[0]?.blocks ?? []) as { text?: string }[]).map(
        (block) => block.text,
      );
      expect(blocks, 'the moved block stays first').toEqual([
        'Zweiter Textblock',
        'Erster Textblock',
      ]);
    });

    await test.step('Zurück fragt bei ungespeicherten Änderungen', async () => {
      const title = boardTitle();
      await title.fill(`${renamed} Entwurf`);
      await page.getByRole('button', { name: 'Zurück', exact: true }).click();
      await expect(mirror(page)).toContainText('Ungespeicherte Änderungen am Moodboard.');

      await page.getByRole('button', { name: 'Weiter bearbeiten', exact: true }).click();
      await expect(title).toHaveValue(`${renamed} Entwurf`);

      await page.getByRole('button', { name: 'Zurück', exact: true }).click();
      await page.getByRole('button', { name: 'Verwerfen', exact: true }).click();
      await expect(page.getByRole('button', { name: renamed, exact: true })).toBeVisible();
    });

    await test.step('nach dem Neuladen zeigt die Oberfläche den gespeicherten Stand', async () => {
      await page.reload();
      await expect(page.locator('canvas[data-rune-canvas]')).toBeVisible();
      // Wait until the inbox is loaded: switching routes during the initial
      // load can leave the boards list empty on a busy server.
      await expect(ideaCard(page, firstTitle)).toBeVisible();
      await page.getByRole('button', { name: 'Moodboards öffnen', exact: true }).click();
      await page.getByRole('button', { name: renamed, exact: true }).click();
      await expect(mirror(page)).toContainText('Moodboard bearbeiten');
      await expect(boardTitle()).toHaveValue(renamed);
      const blockTexts = page.getByRole('textbox', { name: 'Text', exact: true });
      await expect(blockTexts.nth(0)).toHaveValue('Zweiter Textblock');
      await expect(blockTexts.nth(1)).toHaveValue('Erster Textblock');
    });

    await test.step('Moodboard aus einer Mehrfachauswahl erzeugen', async () => {
      await page.getByRole('button', { name: 'Zurück', exact: true }).click();
      await page.getByRole('button', { name: 'Zurück', exact: true }).click();
      await expect(ideaCard(page, firstTitle)).toBeVisible();
      await page.getByRole('button', { name: 'Moodboard zusammenstellen', exact: true }).click();
      await expect(mirror(page)).toContainText(/0 von \d+ Ideen ausgewählt/);
      await ideaCard(page, firstTitle).click();
      await expect(mirror(page)).toContainText(/1 von \d+ Ideen ausgewählt/);
      await ideaCard(page, secondTitle).click();
      await expect(mirror(page)).toContainText(/2 von \d+ Ideen ausgewählt/);

      const generated = `Auswahl ${suffix}`;
      await page
        .getByRole('textbox', { name: 'Titel (optional)', exact: true })
        .fill(generated);
      await page.getByRole('button', { name: 'Moodboard erstellen', exact: true }).click();
      await expect(mirror(page)).toContainText('Moodboard bearbeiten');
      await expect(boardTitle()).toHaveValue(generated);

      const listed = (await listBoards(page.request)).find((board) => board.title === generated);
      expect(listed, 'the generated board exists').toBeTruthy();
      const board = await getBoard(page.request, String(listed?.id));
      const blocks = (board.sections?.[0]?.blocks ?? []) as { text?: string }[];
      expect(blocks.length, 'both selected ideas became blocks').toBe(2);
      expect(blocks.map((block) => block.text).join('\n')).toContain(firstTitle);
      expect(blocks.map((block) => block.text).join('\n')).toContain(secondTitle);
    });

    await test.step('Moodboard direkt aus der Boards-Liste anlegen', async () => {
      await page.getByRole('button', { name: 'Zurück', exact: true }).click();
      await page.getByRole('button', { name: 'Neues Moodboard', exact: true }).click();
      await expect(mirror(page)).toContainText('Moodboard bearbeiten');

      const title = boardTitle();
      await expect(title).toHaveValue('Neues Moodboard');
      const direct = `Direkt ${suffix}`;
      await title.fill(direct);
      await page.getByRole('button', { name: 'Speichern', exact: true }).click();
      await expect(page.getByText(/Gespeichert\./).first()).toBeVisible();

      const listed = (await listBoards(page.request)).find((board) => board.title === direct);
      expect(listed, 'the board created from the list exists').toBeTruthy();
    });
  });
});
