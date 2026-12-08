import { test, expect, Locator, Page } from '@playwright/test';
import {
  TEST_PASSWORD,
  loginAccountant,
  loginEntrepreneur,
  registerEntrepreneur,
} from './helpers';

const accountNewPassword = 'account-new-pass';
const entrepreneurEmail = `personal-${Date.now()}@test.local`;
const entrepreneurPassword = 'entrepreneur-old-pass';
const entrepreneurNewPassword = 'entrepreneur-new-pass';

function passwordForm(page: Page): Locator {
  return page.locator('form').filter({ has: page.locator('input[type="password"]') }).first();
}

function passwordInputs(form: Locator): Locator {
  return form.locator('input[type="password"]');
}

async function fillPasswordChange(page: Page, current: string, next: string, confirmation = next) {
  const form = passwordForm(page);
  const inputs = passwordInputs(form);
  await expect(inputs).toHaveCount(3);
  await inputs.nth(0).fill(current);
  await inputs.nth(1).fill(next);
  await inputs.nth(2).fill(confirmation);
  await form.locator('button[type="submit"], input[type="submit"]').click();
}

async function expectFormError(page: Page) {
  await expect(page.locator('.bg-red-50, [role="alert"]').first()).toBeVisible();
  await expect(page).not.toHaveURL(/\/login/);
}

async function logout(page: Page) {
  await page.goto('/logout');
  await expect(page).toHaveURL(/\/login/);
}

test.describe('personal settings — accountant', () => {
  test.beforeEach(async ({ page }) => {
    await loginAccountant(page);
  });

  test('renders a localized form in the accountant namespace', async ({ page }) => {
    await page.goto('/a/personal');
    await expect(page).toHaveURL(/\/a\/personal$/);
    await expect(page.locator('h1, h2').filter({ hasText: /лозинк|password|личн/i }).first()).toBeVisible();
    await expect(passwordInputs(passwordForm(page))).toHaveCount(3);
    await expect(page.locator('a[href="/e/personal"]')).toHaveCount(0);
  });

  test('rejects short and mismatched passwords without success', async ({ page }) => {
    await page.goto('/a/personal');
    await fillPasswordChange(page, TEST_PASSWORD, 'short', 'different');
    await expectFormError(page);
    await expect(page.locator('.bg-green-50, .bg-emerald-50, [data-success="true"]')).toHaveCount(0);

    await page.goto('/a/personal');
    await fillPasswordChange(page, TEST_PASSWORD, 'short', 'short');
    await expectFormError(page);
  });

  test('rejects a wrong current password and keeps the old credential', async ({ page }) => {
    await page.goto('/a/personal');
    await fillPasswordChange(page, 'wrong-current-password', accountNewPassword);
    await expectFormError(page);
    await logout(page);
    await page.goto('/login');
    await page.fill('input[name="email"]', 'pw@test.local');
    await page.fill('input[name="password"]', TEST_PASSWORD);
    await page.click('#btn-login');
    await page.waitForURL('/a/');
  });

  test('changes the password, keeps the session, and restores the fixture credential', async ({ page }) => {
    await page.goto('/a/personal');
    await fillPasswordChange(page, TEST_PASSWORD, accountNewPassword);
    await expect(page).toHaveURL(/\/a\/personal$/);
    await expect(page).not.toHaveURL(/\/login/);
    await page.goto('/a/');
    await expect(page).not.toHaveURL(/\/login/);

    await logout(page);
    await page.goto('/login');
    await page.fill('input[name="email"]', 'pw@test.local');
    await page.fill('input[name="password"]', accountNewPassword);
    await page.click('#btn-login');
    await page.waitForURL('/a/');

    await page.goto('/a/personal');
    await fillPasswordChange(page, accountNewPassword, TEST_PASSWORD);
    await expect(page).toHaveURL(/\/a\/personal$/);
  });

  test('mobile disclosure keeps the title, orders navigation, and avoids overflow', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto('/a/personal');
    await expect(page.locator('header a[href="/"]').first()).toBeVisible();
    const viewportFits = await page.evaluate(() => document.documentElement.scrollWidth <= document.documentElement.clientWidth);
    expect(viewportFits).toBe(true);

    const mobileMenu = page.locator('header details');
    const disclosure = mobileMenu.locator('summary');
    await expect(disclosure).toBeVisible();
    await expect(mobileMenu.locator('nav a[href^="/a/"], nav a[href="/updates"]').first()).not.toBeVisible();
    await disclosure.click();
    const openMobileMenu = page.locator('header details[open]');
    await expect(openMobileMenu.locator('nav a[href^="/a/"], nav a[href="/updates"]').first()).toBeVisible();
    await expect(openMobileMenu.locator('form[action="/language"]')).toBeVisible();
    await expect(openMobileMenu.locator('a[href="/logout"]')).toBeVisible();

    const navItems = openMobileMenu.locator('nav > *');
    const logoutIndex = await navItems.evaluateAll(items => items.findIndex(item => item.matches('a[href="/logout"]') || (item as HTMLElement).querySelector('a[href="/logout"]')));
    const languageIndex = await navItems.evaluateAll(items => items.findIndex(item => item.matches('form[action="/language"]') || (item as HTMLElement).querySelector('form[action="/language"]')));
    expect(logoutIndex).toBeGreaterThan(languageIndex);
  });

  test('desktop retains the accountant navigation', async ({ page }) => {
    await page.goto('/a/personal');
    const desktopNav = page.locator('header > div > nav');
    await expect(desktopNav).toBeVisible();
    await expect(desktopNav.locator('a[href="/"]')).toBeVisible();
    await expect(desktopNav.locator('a[href="/logout"]')).toBeVisible();
    await expect(desktopNav.locator('form[action="/language"]')).toBeVisible();
  });
});

test.describe('personal settings — entrepreneur', () => {
  test.beforeAll(async ({ browser }) => {
    const page = await browser.newPage();
    await registerEntrepreneur(page, entrepreneurEmail, entrepreneurPassword);
    await page.close();
  });

  test.beforeEach(async ({ page }) => {
    await loginEntrepreneur(page, entrepreneurEmail, entrepreneurPassword);
  });

  test('renders the equivalent localized form in the entrepreneur namespace', async ({ page }) => {
    await page.goto('/e/personal');
    await expect(page).toHaveURL(/\/e\/personal$/);
    await expect(page.locator('h1, h2').filter({ hasText: /лозинк|password|личн/i }).first()).toBeVisible();
    await expect(passwordInputs(passwordForm(page))).toHaveCount(3);
    await expect(page.locator('a[href="/a/personal"]')).toHaveCount(0);
  });

  test('rejects invalid input and wrong current password', async ({ page }) => {
    await page.goto('/e/personal');
    await fillPasswordChange(page, entrepreneurPassword, 'short', 'mismatch');
    await expectFormError(page);
    await page.goto('/e/personal');
    await fillPasswordChange(page, 'wrong-current-password', entrepreneurNewPassword);
    await expectFormError(page);
  });

  test('changes the password, retains the session, and restores the user credential', async ({ page }) => {
    await page.goto('/e/personal');
    await fillPasswordChange(page, entrepreneurPassword, entrepreneurNewPassword);
    await expect(page).toHaveURL(/\/e\/personal$/);
    await page.goto('/e/');
    await expect(page).not.toHaveURL(/\/login/);

    await logout(page);
    await page.goto('/login');
    await page.click('#tab-entrepreneur');
    await page.fill('input[name="email"]', entrepreneurEmail);
    await page.fill('input[name="password"]', entrepreneurNewPassword);
    await page.click('#btn-login');
    await page.waitForURL('/e/');

    await page.goto('/e/personal');
    await fillPasswordChange(page, entrepreneurNewPassword, entrepreneurPassword);
    await expect(page).toHaveURL(/\/e\/personal$/);
  });

  test('mobile sidebar retains its behavior and includes personal settings', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto('/e/personal');
    await expect(page.locator('aside a[href="/e/personal"], nav a[href="/e/personal"]')).toBeVisible();
  });
});
