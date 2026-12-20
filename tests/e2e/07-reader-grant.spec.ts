import { expect, test } from '@playwright/test';
import {
  createIdea,
  expectDenied,
  grantIdea,
  idOf,
  listGrants,
  me,
  revokeIdeaGrant,
  routes,
  testLogin,
  uniqueUser,
  uploadAsset,
} from './support/api';
import { ensureFixtures, fixtures } from './support/fixtures';

// A grant is read access for one account. The owner-side grant management
// has no mirrored control yet, so the grant itself is created and withdrawn
// over the documented HTTP API; everything the reader can observe (detail,
// assets, direct preview link) is checked against the real server.
test.describe.serial('Lesezugriff über eine Freigabe', () => {
  test.beforeAll(() => ensureFixtures());

  test('Leser sieht die Idee nur lesend und verliert sie beim Widerruf', async ({ browser }) => {
    const owner = uniqueUser('grant-owner');
    const reader = uniqueUser('grant-reader');
    const ownerContext = await browser.newContext();
    const readerContext = await browser.newContext();
    try {
      await testLogin(ownerContext.request, owner);
      await testLogin(readerContext.request, reader);

      const idea = await createIdea(ownerContext.request, {
        title: 'Geteilte Idee',
        body: 'Nur lesbar für den zweiten Account.',
      });
      const ideaId = idOf(idea);
      const asset = await uploadAsset(ownerContext.request, ideaId, fixtures.normal);
      const assetId = idOf(asset);

      await test.step('ohne Freigabe kein Zugriff', async () => {
        expectDenied(
          await readerContext.request.get(routes.idea(ideaId)),
          'idea before the grant',
        );
        expectDenied(
          await readerContext.request.get(routes.assetPreview(assetId)),
          'preview before the grant',
        );
      });

      const grant = await grantIdea(ownerContext.request, ideaId, reader.email);
      expect(grant.email).toBe(reader.email);
      expect(grant.user_id, 'the grant names the reader account').toBeTruthy();
      expect(
        (await listGrants(ownerContext.request, ideaId)).some(
          (entry) => entry.user_id === grant.user_id && !entry.revoked_at,
        ),
        'the owner sees the active grant',
      ).toBe(true);

      await test.step('Leser sieht die Idee nur lesend', async () => {
        const detail = await readerContext.request.get(routes.idea(ideaId));
        expect(detail).toBeOK();
        const body = (await detail.json()) as {
          role?: string;
          idea?: { id?: string };
          assets?: { id?: string }[];
        };
        expect(body.role, 'the detail is marked as reader access').toBe('reader');
        expect(body.idea?.id).toBe(ideaId);
        expect(
          (body.assets ?? []).map((entry) => entry.id),
          'the shared asset is listed for the reader',
        ).toContain(assetId);

        const preview = await readerContext.request.get(routes.assetPreview(assetId));
        expect(preview, 'the granted reader may open the preview').toBeOK();
        expect(preview.headers()['content-type'] ?? '').toMatch(/^image\//);

        // Read-only: editing and the owner-side grant list stay closed.
        const { csrf } = await me(readerContext.request);
        const patch = await readerContext.request.patch(routes.idea(ideaId), {
          headers: { 'X-CSRF-Token': csrf },
          data: { title: 'Vom Leser geändert' },
        });
        expectDenied(patch, 'a reader may not edit the idea');
        expectDenied(
          await readerContext.request.get(routes.ideaGrants(ideaId)),
          'a reader may not list the grants',
        );
      });

      await test.step('Widerruf schließt auch den direkten Medienlink', async () => {
        await revokeIdeaGrant(ownerContext.request, ideaId, grant.user_id);
        expectDenied(
          await readerContext.request.get(routes.idea(ideaId)),
          'idea after the revocation',
        );
        expectDenied(
          await readerContext.request.get(routes.assetPreview(assetId)),
          'direct preview after the revocation',
        );
        const grants = await listGrants(ownerContext.request, ideaId);
        expect(
          grants.find((entry) => entry.user_id === grant.user_id)?.revoked_at,
          'the owner sees the revoked grant',
        ).toBeTruthy();
      });
    } finally {
      await ownerContext.close();
      await readerContext.close();
    }
  });
});
