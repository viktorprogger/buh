import { test, expect } from '@playwright/test';
import { loginAccountant, createEntrepreneur, uniquePib } from './helpers';

test.describe('accountant decision upload relocation', () => {
  test.beforeEach(async ({ page }) => {
    await loginAccountant(page);
  });

  test('list links to the decision upload page without an upload form', async ({ page }) => {
    await expect(page.locator('form[action="/a/process"]')).toHaveCount(0);

    const link = page.locator('a[href="/a/entrepreneurs/new#decision-upload"]');
    await expect(link).toBeVisible();
  });

  test('new entrepreneur page shows decision upload before manual creation', async ({ page }) => {
    await page.goto('/a/entrepreneurs/new');

    const decisionUpload = page.locator('#decision-upload');
    await expect(decisionUpload).toBeVisible();
    await expect(decisionUpload.locator('form[action="/a/process"]')).toBeVisible();
    await expect(decisionUpload.locator('#decision-pdfs')).toBeVisible();

    const bodyText = await page.locator('body').innerText();
    expect(bodyText).toMatch(/RESPOR/i);
    expect(bodyText).toMatch(/RESDOP/i);
    expect(bodyText).toMatch(/(?:2\s+PDF|два\s+PDF)/i);
    expect(bodyText).toMatch(/(?:10[\s\S]*(?:фил|фајл|file)[\s\S]*5[\s\S]*(?:пауш|paush)|5[\s\S]*(?:пауш|paush)[\s\S]*10[\s\S]*(?:фил|фајл|file))/i);

    const manualCreate = page.locator('#manual-create');
    await expect(manualCreate).toBeVisible();
    expect(await page.evaluate(() => {
      const decision = document.querySelector('#decision-upload');
      const manual = document.querySelector('#manual-create');
      return !!decision && !!manual &&
        !!(decision.compareDocumentPosition(manual) & Node.DOCUMENT_POSITION_FOLLOWING);
    })).toBe(true);
  });

  test('entrepreneur detail links to uploading new decisions', async ({ page }) => {
    const entrepreneurURL = await createEntrepreneur(page, 'Decision link test', uniquePib());
    await page.goto(entrepreneurURL);

    const link = page.locator('a[href="/a/entrepreneurs/new#decision-upload"]');
    await expect(link).toBeVisible();
    await expect(link).toContainText(/(?:нов(?:е|а|их).*?(?:одлу|решењ)|upload.*new.*decision)/i);
  });
});
