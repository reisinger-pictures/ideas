import { expect, test } from '@playwright/test';
import { logout, me, routes, testLogin, uniqueUser } from './support/api';
import { gotoApp, tryLogoutViaUi } from './support/ui';

// Two loopback test identities log in one after the other: the session cookie
// must switch cleanly and /api/me must always reflect the active account.
test.describe.serial('Anmeldung', () => {
  test('wechselt zwischen zwei Testkonten und meldet sich ab', async ({ page }) => {
    const first = uniqueUser('erste');
    const second = uniqueUser('zweite');

    await test.step('erstes Konto anmelden', async () => {
      await testLogin(page.request, first);
      await gotoApp(page);
      // The inbox is the Rune canvas; the mirror is its readable DOM.
      await expect(page.locator('canvas[data-rune-canvas]')).toBeVisible();
      expect((await me(page.request)).body.user.email).toBe(first.email);
    });

    await test.step('zweites Konto anmelden', async () => {
      // A new test-login replaces the session cookie of the same context.
      await testLogin(page.request, second);
      await page.reload();
      await expect(page.locator('canvas[data-rune-canvas]')).toBeVisible();
      expect((await me(page.request)).body.user.email).toBe(second.email);
    });

    await test.step('abmelden', async () => {
      let after;
      if (await tryLogoutViaUi(page)) {
        after = await page.request.get(routes.me);
      } else {
        // Until the logout control is mirrored, use the auth route directly.
        after = await logout(page.request);
      }
      expect([401, 403], 'no session is left after logout').toContain(after.status());
    });
  });
});
