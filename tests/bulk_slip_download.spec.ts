import { test, expect, Page } from '@playwright/test';
import { readFile } from 'node:fs/promises';
import { inflateRawSync } from 'node:zlib';
import {
  createAccountantSlip,
  createEntrepreneur,
  createEntrepreneurSlip,
  login,
  loginEntrepreneur,
  pairEntrepreneur,
  registerEntrepreneur,
} from './helpers';

async function assertZipDownload(
  page: Page,
  expectedZipFilename: string,
  expectedPdfEntryNames: string[],
) {
  const downloadPromise = page.waitForEvent('download');
  await page.locator('#btn-download-selected').click();
  const download = await downloadPromise;
  expect(download.suggestedFilename()).toBe(expectedZipFilename);
  const path = await download.path();
  expect(path).not.toBeNull();
  const bytes = await readFile(path!);
  expect(bytes.subarray(0, 4).toString('binary')).toBe('PK\x03\x04');

  const endOfCentralDirectory = bytes.lastIndexOf(Buffer.from('PK\x05\x06', 'binary'));
  expect(endOfCentralDirectory).toBeGreaterThanOrEqual(0);
  const entryCount = bytes.readUInt16LE(endOfCentralDirectory + 10);
  const centralDirectoryOffset = bytes.readUInt32LE(endOfCentralDirectory + 16);
  expect(entryCount).toBe(2);

  let cursor = centralDirectoryOffset;
  const entries: string[] = [];
  for (let i = 0; i < entryCount; i += 1) {
    expect(bytes.subarray(cursor, cursor + 4).toString('binary')).toBe('PK\x01\x02');
    const compressionMethod = bytes.readUInt16LE(cursor + 10);
    const compressedSize = bytes.readUInt32LE(cursor + 20);
    const fileNameLength = bytes.readUInt16LE(cursor + 28);
    const extraLength = bytes.readUInt16LE(cursor + 30);
    const commentLength = bytes.readUInt16LE(cursor + 32);
    const localHeaderOffset = bytes.readUInt32LE(cursor + 42);
    const fileName = bytes
      .subarray(cursor + 46, cursor + 46 + fileNameLength)
      .toString('utf8');
    entries.push(fileName);

    expect(bytes.subarray(localHeaderOffset, localHeaderOffset + 4).toString('binary')).toBe('PK\x03\x04');
    const localFileNameLength = bytes.readUInt16LE(localHeaderOffset + 26);
    const localExtraLength = bytes.readUInt16LE(localHeaderOffset + 28);
    const payloadStart = localHeaderOffset + 30 + localFileNameLength + localExtraLength;
    const compressedPayload = bytes.subarray(payloadStart, payloadStart + compressedSize);
    const payload = compressionMethod === 8
      ? inflateRawSync(compressedPayload)
      : compressedPayload;
    expect(payload.subarray(0, 5).toString('ascii')).toBe('%PDF-');

    cursor += 46 + fileNameLength + extraLength + commentLength;
  }
  expect(entries).toEqual(expectedPdfEntryNames);
}

test.describe('entrepreneur bulk slip ZIP download', () => {
  const email = `bulk-slips-${Date.now()}@test.local`;
  const password = 'bulk-slips-pass-123';
  let firstPurpose = '';
  let secondPurpose = '';

  test.beforeAll(async ({ browser }) => {
    const page = await browser.newPage();
    await registerEntrepreneur(page, email, password);
    firstPurpose = `zip-entrepreneur-1-${Date.now()}`;
    secondPurpose = `zip-entrepreneur-2-${Date.now()}`;
    await createEntrepreneurSlip(page, firstPurpose);
    await createEntrepreneurSlip(page, secondPurpose);
    await page.close();
  });

  test('select-all downloads selected slips as a ZIP', async ({ page }) => {
    await loginEntrepreneur(page, email, password);
    await page.goto('/e/slips');

    const button = page.locator('#btn-download-selected');
    await expect(button).toBeHidden();
    const table = page.locator('table').first();
    const selectAll = table.locator('.slip-select-all');
    await selectAll.check();
    await expect(selectAll).toBeChecked();
    await expect(table.locator('.slip-select:checked')).toHaveCount(2);
    await expect(button).toBeVisible();

    await assertZipDownload(page, 'uplatnice-slip.zip', [
      `uplatnica-slip-${firstPurpose}.pdf`,
      `uplatnica-slip-${secondPurpose}.pdf`,
    ]);
  });
});

function accountantList(page: Page) {
  return page.locator('#index-list');
}

function currentDownloadAction(page: Page) {
  return page.locator('#btn-download-current, [data-download-type="current"]');
}

function advanceDownloadAction(page: Page) {
  return page.locator('#btn-download-advance, [data-download-type="advance"]');
}

function accountantRowsForNames(page: Page, names: string[]) {
  return names.map(name => accountantList(page).locator(`tbody tr[data-entrepreneur-name="${name}"]`));
}

async function createAccountantListRows(page: Page, count: number): Promise<string[]> {
  await login(page);
  const names: string[] = [];
  for (let i = 0; i < count; i += 1) {
    const name = `Предузетник bulk ${Date.now()} ${i}`;
    names.push(name);
    await createEntrepreneur(page, name);
  }
  await page.goto('/a/?sort=name&dir=desc');
  return names;
}

async function fulfillGroupedDownload(route: import('@playwright/test').Route, status: 'success' | 'missing' | 'error') {
  if (status === 'success') {
    await route.fulfill({
      status: 200,
      headers: {
        'Content-Type': 'application/zip',
        'Content-Disposition': 'attachment; filename="uplatnice-test.zip"',
        'X-Slip-Count': '1',
      },
      body: Buffer.from([0x50, 0x4b, 0x03, 0x04, 0x74, 0x65, 0x73, 0x74]),
    });
    return;
  }
  await route.fulfill({
    status: status === 'missing' ? 404 : 500,
    contentType: 'application/json',
    body: JSON.stringify({ code: status }),
  });
}

test.describe('accountant entrepreneurs-list grouped slip download UI', () => {
  test('selects visible rows, supports select-all, and rejects grouped actions at zero selection', async ({ page }) => {
    const names = await createAccountantListRows(page, 2);
    const list = accountantList(page);
    const rows = list.locator('tbody tr');
    const selectAll = list.locator('thead input[type="checkbox"]');
    const current = currentDownloadAction(page);
    const advance = advanceDownloadAction(page);

    await expect(selectAll).toBeVisible();
    await expect(current).toBeDisabled();
    await expect(advance).toBeDisabled();
    await expect(rows.locator('input[type="checkbox"]:checked')).toHaveCount(0);

    await selectAll.check();
    await expect(rows.locator('input[type="checkbox"]:checked')).toHaveCount(await rows.count());
    await expect(current).toBeEnabled();
    await expect(advance).toBeEnabled();
    await selectAll.uncheck();
    await expect(current).toBeDisabled();
    await expect(advance).toBeDisabled();

    // The list renders Serbian Cyrillic entrepreneur names and the paушал name is a card link.
    for (const row of accountantRowsForNames(page, names)) {
      await expect(row).toBeVisible();
      await expect(row.locator('a[href^="/a/entrepreneurs/"]')).toBeVisible();
    }
  });

  test('starts one independent request per selected row in parallel', async ({ page }) => {
    const names = await createAccountantListRows(page, 2);
    const requests: string[] = [];
    const releases: Array<() => Promise<void>> = [];
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().method()).toBe('POST');
      requests.push(new URL(route.request().url()).searchParams.get('type') ?? '');
      await new Promise<void>(resolve => releases.push(async () => {
        await fulfillGroupedDownload(route, 'success');
        resolve();
      }));
    });

    const rows = accountantRowsForNames(page, names);
    for (const row of rows) await row.locator('input[type="checkbox"]').check();
    await currentDownloadAction(page).click();

    await expect.poll(() => requests.length).toBe(2);
    expect(requests).toEqual(['current', 'current']);
    expect(releases).toHaveLength(2);
    const modal = page.locator('#bulk-download-modal');
    const modalRows = modal.locator('.bulk-download-row');
    await expect(modalRows).toHaveCount(2);
    for (const row of [modalRows.nth(0), modalRows.nth(1)]) {
      await expect(row.locator('[data-status-marker]')).toBeVisible();
      await expect(row.locator('[data-status-marker]')).toHaveText('…');
    }
    const downloads: import('@playwright/test').Download[] = [];
    const onDownload = (download: import('@playwright/test').Download) => downloads.push(download);
    page.on('download', onDownload);
    try {
      await Promise.all(releases.map(release => release()));
      await expect.poll(() => downloads.length).toBe(2);
      expect(new Set(downloads).size).toBe(2);
    } finally {
      page.off('download', onDownload);
    }

    await expect(modalRows).toHaveCount(2);
    await expect(modal).toContainText(names[0]);
    await expect(modal).toContainText(names[1]);
    for (const row of [modalRows.nth(0), modalRows.nth(1)]) {
      await expect(row).toHaveAttribute('data-state', 'success');
      await expect(row.locator('[data-status-marker]')).toBeVisible();
      await expect(row.locator('[data-status-marker]')).toHaveText('✓');
      await expect(row.locator('[data-count]')).toHaveText(/1/);
    }
  });

  test('keeps success, missing, and generic failure results independent', async ({ page }) => {
    const names = await createAccountantListRows(page, 3);
    let index = 0;
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().method()).toBe('POST');
      const result = (['success', 'missing', 'error'] as const)[index++];
      await fulfillGroupedDownload(route, result);
    });
    for (const row of accountantRowsForNames(page, names)) await row.locator('input[type="checkbox"]').check();
    await currentDownloadAction(page).click();

    const modal = page.locator('#bulk-download-modal');
    const modalRows = modal.locator('.bulk-download-row');
    await expect(modalRows).toHaveCount(3);
    await expect(modalRows.nth(0)).toHaveAttribute('data-state', 'success');
    await expect(modalRows.nth(0).locator('[data-status-marker]')).toBeVisible();
    await expect(modalRows.nth(0).locator('[data-status-marker]')).toHaveText('✓');
    await expect(modalRows.nth(1)).toHaveAttribute('data-state', 'missing');
    await expect(modalRows.nth(1).locator('[data-status-marker]')).toBeVisible();
    await expect(modalRows.nth(1).locator('[data-status-marker]')).toHaveText('✕');
    await expect(modalRows.nth(2)).toHaveAttribute('data-state', 'error');
    await expect(modalRows.nth(2).locator('[data-status-marker]')).toBeVisible();
    await expect(modalRows.nth(2).locator('[data-status-marker]')).toHaveText('✕');
    await expect(modal).toContainText(/1.*(преузето|downloaded)/i);
    await expect(modal).toContainText(/0.*(недостаје|missing)/i);
    await expect(modal).toContainText(/(недоступно|unavailable|грешка|error)/i);
    await expect(modal).toContainText(/делимично|partial/i);
  });

  test('shows all-missing summary and links upload guidance to accountant flow', async ({ page }) => {
    const names = await createAccountantListRows(page, 2);
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().method()).toBe('POST');
      await fulfillGroupedDownload(route, 'missing');
    });
    for (const row of accountantRowsForNames(page, names)) await row.locator('input[type="checkbox"]').check();
    await advanceDownloadAction(page).click();

    const modal = page.locator('#bulk-download-modal');
    await expect(modal.locator('.bulk-download-row').first().locator('a[href^="/a/entrepreneurs/"]')).toContainText(names[0]);
    await expect(modal).toContainText(/0/);
    await expect(modal).toContainText(/(сви.*недоста|all.*missing)/i);
    const guidance = page.locator('a').filter({ hasText: /одлук|upload|отпрем/i }).last();
    await expect(guidance).toBeVisible();
    await expect(guidance).toHaveAttribute('href', '/a/entrepreneurs/new#decision-upload');
    await expect(guidance).not.toHaveAttribute('href', /\/e\/slips\/upload/);
  });

  test('treats an HTML login response as an unavailable download', async ({ page }) => {
    const names = await createAccountantListRows(page, 1);
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().method()).toBe('POST');
      await route.fulfill({
        status: 200,
        contentType: 'text/html',
        body: '<!doctype html><html><body>Login</body></html>',
      });
    });

    const row = accountantList(page).locator('tbody tr').first();
    await expect(row).toBeVisible();
    await row.locator('input[type="checkbox"]').check();
    await currentDownloadAction(page).click();

    const modalRow = page.locator('#bulk-download-modal .bulk-download-row').first();
    await expect(modalRow).toHaveAttribute('data-state', 'error');
    await expect(modalRow.locator('[data-status-marker]')).toHaveText('✕');
    await expect(modalRow.locator('[data-count]')).toHaveText('—');
  });

  test('redirects to login when grouped download authentication expires', async ({ page }) => {
    const names = await createAccountantListRows(page, 1);
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().headers()['x-requested-with']).toBe('XMLHttpRequest');
      await route.fulfill({
        status: 401,
        body: '',
      });
    });

    await page.context().clearCookies();
    const row = accountantList(page).locator('tbody tr').first();
    await row.locator('input[type="checkbox"]').check();
    await currentDownloadAction(page).click();

    await page.waitForURL('**/login');
  });

  test('keeps the modal close action reachable for a full page selection', async ({ page }) => {
    const names = await createAccountantListRows(page, 10);
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().method()).toBe('POST');
      await fulfillGroupedDownload(route, 'missing');
    });

    await accountantList(page).locator('thead input[type="checkbox"]').check();
    await currentDownloadAction(page).click();

    const modal = page.locator('#bulk-download-modal');
    await expect(modal.locator('.bulk-download-row')).toHaveCount(names.length);
    await expect(modal.locator('[data-bulk-summary]')).toContainText(/10.*(недостаје|missing)/i);
    const close = modal.locator('[data-bulk-close]');
    await close.scrollIntoViewIfNeeded();
    await close.click();
    await expect(modal).toBeHidden();
  });

  test('ignores stale generation results after starting a newer grouped run', async ({ page }) => {
    const names = await createAccountantListRows(page, 2);
    const requests: string[] = [];
    const releases: Record<'current' | 'advance', Array<() => Promise<void>>> = {
      current: [],
      advance: [],
    };
    await page.route('**/a/entrepreneurs/*/slips/download?type=*', async route => {
      expect(route.request().method()).toBe('POST');
      const type = new URL(route.request().url()).searchParams.get('type');
      expect(type === 'current' || type === 'advance').toBeTruthy();
      requests.push(type!);
      await new Promise<void>(resolve => releases[type as 'current' | 'advance'].push(async () => {
        await fulfillGroupedDownload(route, 'success');
        resolve();
      }));
    });

    for (const row of accountantRowsForNames(page, names)) await row.locator('input[type="checkbox"]').check();
    await currentDownloadAction(page).click();
    await expect.poll(() => requests.length).toBe(2);
    await page.locator('[data-bulk-close]').click();

    await advanceDownloadAction(page).click();
    await expect.poll(() => requests.length).toBe(4);
    const modal = page.locator('#bulk-download-modal');
    const modalRows = modal.locator('.bulk-download-row');
    await expect(modalRows).toHaveCount(2);
    for (const row of [modalRows.nth(0), modalRows.nth(1)]) {
      await expect(row.locator('[data-status-marker]')).toHaveText('…');
    }

    await Promise.all(releases.current.map(release => release()));
    await expect(modal.locator('[data-bulk-summary]')).toHaveText('');
    for (const row of [modalRows.nth(0), modalRows.nth(1)]) {
      await expect(row.locator('[data-status-marker]')).toHaveText('…');
    }

    await Promise.all(releases.advance.map(release => release()));
    await expect(modal.locator('[data-bulk-summary]')).toContainText(/2.*(преузето|downloaded)/i);
    await expect(modal.locator('[data-bulk-summary]')).toContainText(/0/);
    for (const row of [modalRows.nth(0), modalRows.nth(1)]) {
      await expect(row).toHaveAttribute('data-state', 'success');
      await expect(row.locator('[data-status-marker]')).toHaveText('✓');
      await expect(row.locator('[data-count]')).toHaveText(/1/);
    }
  });

  test('clears visible-page selection after HTMX pagination replacement', async ({ page }) => {
    const names = await createAccountantListRows(page, 21);
    const list = accountantList(page);
    await list.locator('tbody tr').first().locator('input[type="checkbox"]').check();
    const next = list.locator('a[hx-get]').filter({ hasText: /след|next/i }).last();
    await expect(next).toBeVisible();
    await next.click();
    await expect(list.locator('tbody tr input[type="checkbox"]:checked')).toHaveCount(0);
    await expect(currentDownloadAction(page)).toBeDisabled();
    await expect(advanceDownloadAction(page)).toBeDisabled();
  });
});

test.describe('accountant managed-entrepreneur bulk slip ZIP download', () => {
  const entrepreneurEmail = `managed-bulk-slips-${Date.now()}@test.local`;
  const entrepreneurPassword = 'managed-bulk-slips-pass-123';
  let entrepreneurPath: string;
  let entrepreneurName = '';
  let firstPurpose = '';
  let secondPurpose = '';

  test.beforeAll(async ({ browser }) => {
    const accountantPage = await browser.newPage();
    const entrepreneurPage = await browser.newPage();
    await login(accountantPage);
    await registerEntrepreneur(entrepreneurPage, entrepreneurEmail, entrepreneurPassword);
    entrepreneurName = `zip-managed-${Date.now()}`;
    firstPurpose = `zip-managed-1-${Date.now()}`;
    secondPurpose = `zip-managed-2-${Date.now()}`;
    entrepreneurPath = await createEntrepreneur(accountantPage, entrepreneurName);
    const pathParts = entrepreneurPath.split('/').filter(Boolean);
    const entrepreneurID = pathParts[pathParts.length - 1];
    await pairEntrepreneur(accountantPage, entrepreneurPage, entrepreneurID);
    await createAccountantSlip(accountantPage, entrepreneurPath, firstPurpose);
    await createAccountantSlip(accountantPage, entrepreneurPath, secondPurpose);
    await accountantPage.close();
    await entrepreneurPage.close();
  });

  test('select-all downloads managed entrepreneur slips as a ZIP', async ({ page }) => {
    await login(page);
    await page.goto(entrepreneurPath);

    const button = page.locator('#btn-download-selected');
    await expect(button).toBeHidden();
    const table = page.locator('#slip-tab-latest table').first();
    await table.locator('.slip-select-all').check();
    await expect(table.locator('.slip-select:checked')).toHaveCount(2);
    await expect(button).toBeVisible();

    await assertZipDownload(page, `uplatnice-${entrepreneurName}.zip`, [
      `uplatnica-${entrepreneurName}-${firstPurpose}.pdf`,
      `uplatnica-${entrepreneurName}-${secondPurpose}.pdf`,
    ]);
  });
});
