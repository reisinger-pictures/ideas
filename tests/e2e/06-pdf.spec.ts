import { expect, test } from '@playwright/test';
import {
  createBoard,
  createIdea,
  downloadPublicationPdf,
  idOf,
  publishBoard,
  setBoardContent,
  testLogin,
  uniqueUser,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';
import { randomUUID } from 'node:crypto';

test.describe.serial('PDF-Export', () => {
  test.beforeAll(() => ensureFixtures());

  test('liefert ein nicht leeres PDF der Veröffentlichung', async ({ page, request }) => {
    const owner = uniqueUser('pdf');
    await testLogin(page.request, owner);

    // Give the stand real content: one image plus a text block.
    const idea = await createIdea(page.request, { title: 'PDF-Idee', body: 'Synthetischer Inhalt' });
    const asset = await uploadAsset(page.request, idOf(idea), fixtures.normal);
    const board = await createBoard(page.request, `PDF-Board ${randomUUID().slice(0, 8)}`);
    await setBoardContent(page.request, String(board.id), [
      {
        title: 'Galerie',
        blocks: [
          { kind: 'image', asset_id: idOf(asset) },
          { kind: 'text', text: 'Synthetischer Begleittext' },
        ],
      },
    ]);
    const publication = await publishBoard(page.request, String(board.id));
    expect(
      publication.token,
      `publish exposes a share token: ${JSON.stringify(publication.raw)}`,
    ).toBeTruthy();

    // No cookies: the PDF is a public part of the guest page.
    const pdf = await downloadPublicationPdf(request, publication.token);
    expect(pdf.status()).toBe(200);
    const body = await pdf.body();
    expect(body.subarray(0, 4).toString('latin1'), 'PDF magic header').toBe('%PDF');
    expect(body.length, 'the PDF is not empty').toBeGreaterThan(1024);
  });
});
