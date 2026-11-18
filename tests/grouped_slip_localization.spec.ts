import { test, expect } from '@playwright/test';
import { loginAccountant } from './helpers';

// These are intentionally user-facing contract checks: the controls must explain
// the two distinct actions without relying on implementation IDs or translations.
test.describe('grouped slip download localization', () => {
  test('accountant list explains current and advance downloads in Serbian', async ({ page }) => {
    await loginAccountant(page);
    await page.goto('/a/');

    const current = page.locator('#btn-download-current, [data-download-type="current"]').first();
    const advance = page.locator('#btn-download-advance, [data-download-type="advance"]').first();
    await expect(current).toBeVisible();
    await expect(advance).toBeVisible();

    const currentHint = await current.getAttribute('title');
    const advanceHint = await advance.getAttribute('title');
    expect(currentHint).toBeTruthy();
    expect(advanceHint).toBeTruthy();

    expect(currentHint).toMatch(/текућ/i);
    expect(currentHint).toMatch(/изабран.*предузетник/i);
    expect(currentHint).toMatch(/без аконтац|не.?аконтац/i);

    expect(advanceHint).toMatch(/текућ/i);
    expect(advanceHint).toMatch(/изабран.*предузетник/i);
    expect(advanceHint).toMatch(/аконтац/i);
  });

  test('updates feed contains the production grouped-download announcement', async ({ page }) => {
    await loginAccountant(page);
    await page.goto('/updates');

    const update = page.locator('article[data-testid="update-item"]').filter({
      has: page.locator('time[datetime="2026-11-14"]'),
    });
    await expect(update).toHaveCount(1);

    await expect(update.locator('h2')).toContainText(/уплатниц.*више.*предузетник/i);
    const body = update.locator('div.mt-3');
    await expect(body).toContainText(/изабер.*предузетник/i);
    await expect(body).toContainText(/лист/i);
    await expect(body).toContainText(/текућ/i);
    await expect(body).toContainText(/аконтац/i);
  });
});
