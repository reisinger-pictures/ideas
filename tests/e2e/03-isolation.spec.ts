import { expect, test } from '@playwright/test';
import {
  createIdea,
  expectDenied,
  idOf,
  listIdeas,
  routes,
  testLogin,
  uniqueMarker,
  uniqueUser,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';

// Everything of user A must be invisible to user B: in lists, by a guessed id,
// through search and through a direct media URL.
test.describe.serial('Isolation zwischen Konten', () => {
  test.beforeAll(() => ensureFixtures());

  test('Konto B sieht Idee und Bild von Konto A nicht', async ({ browser }) => {
    const owner = uniqueUser('owner');
    const other = uniqueUser('other');
    const marker = uniqueMarker('geheim');

    const contextA = await browser.newContext();
    const contextB = await browser.newContext();
    try {
      await testLogin(contextA.request, owner);
      await testLogin(contextB.request, other);

      const idea = await createIdea(contextA.request, {
        title: 'Private Idee',
        body: `Geheime Notiz ${marker}`,
      });
      const ideaId = idOf(idea);
      const asset = await uploadAsset(contextA.request, ideaId, fixtures.normal);
      const assetId = idOf(asset);

      await test.step('nicht in der Liste', async () => {
        const list = await listIdeas(contextB.request);
        expect(list.some((entry) => entry.id === ideaId), 'foreign idea in list').toBe(false);
      });

      await test.step('nicht über eine geratene Id', async () => {
        const guessed = await contextB.request.get(routes.idea(ideaId));
        expectDenied(guessed, 'foreign idea id');
      });

      await test.step('nicht über die Suche', async () => {
        const results = await listIdeas(contextB.request, marker);
        expect(results.some((entry) => entry.id === ideaId), 'foreign idea in search').toBe(false);
      });

      await test.step('nicht über die Medien-URL', async () => {
        const media = await contextB.request.get(routes.assetPreview(assetId));
        expectDenied(media, 'foreign asset preview');
      });
    } finally {
      await contextA.close();
      await contextB.close();
    }
  });
});
