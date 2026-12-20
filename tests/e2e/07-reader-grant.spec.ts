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
import { gotoApp, ideaCard } from './support/ui';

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
    const readerPage = await readerContext.newPage();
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

      await test.step('Leser findet die Idee im UI und kann sie nur lesen', async () => {
        await gotoApp(readerPage);

        // The entry lives in the inbox, not behind a direct link.
        await readerPage.getByRole('button', { name: 'Mit mir geteilt', exact: true }).click();
        await ideaCard(readerPage, 'Geteilte Idee').click();

        await expect(readerPage.getByText('Geteilte Idee – nur lesbar').first()).toBeVisible({
          timeout: 20_000,
        });
        await expect(readerPage.getByText('Geteilte Idee', { exact: true }).first()).toBeVisible();
        // Read-only: the detail offers nothing to type into. Rune keeps an
        // inert IME mirror textarea in the DOM, so every textbox must be inert.
        for (const box of await readerPage.getByRole('textbox').all()) {
          await expect(box, 'no editable field in the reader detail').toHaveAttribute('inert', '');
        }
        for (const name of [
          'Speichern',
          'Status ändern',
          'Tags speichern',
          'Archivieren',
          'Löschen',
          'Ins Moodboard',
          'Aufnehmen',
        ]) {
          await expect(
            readerPage.getByRole('button', { name, exact: true }),
            `${name} must not be offered to a reader`,
          ).toHaveCount(0);
        }

        await readerPage.getByRole('button', { name: 'Zurück', exact: true }).click();
      });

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
        // The shared list reloads on the next visit and no longer shows it.
        // The chip row moves when the view switches, so wait for each view to
        // settle before the next click: a click on stale coordinates misses.
        await readerPage.getByRole('button', { name: '‹ Meine Ideen', exact: true }).click();
        await expect(
          readerPage.getByText('Was möchtest du einmal fotografieren?').first(),
        ).toBeVisible({ timeout: 20_000 });
        await readerPage.getByRole('button', { name: 'Mit mir geteilt', exact: true }).click();
        await expect(readerPage.getByText('Nur lesbar.').first()).toBeVisible({ timeout: 20_000 });
        await expect(readerPage.getByText('Noch nichts mit dir geteilt.').first()).toBeVisible({
          timeout: 20_000,
        });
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
