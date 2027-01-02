// The panel where an author shares an app, on the app's page and on Apps.
import { expect, test } from '@playwright/test';

const panel = (page) => page.getByRole('dialog', { name: 'Share plant-diary' });
const values = (request) => Object.fromEntries(new URLSearchParams(request.postData()));

async function caught(page, where) {
  const sent = [];
  await page.route(where, (route) => { sent.push(route.request()); return route.fulfill({ body: 'sent' }); });
  return sent;
}

for (const javaScriptEnabled of [true, false]) {
  test(`one click adds whom it suggests, ${javaScriptEnabled ? 'with' : 'without'} scripts`, async ({ browser, baseURL }) => {
    const context = await browser.newContext({ baseURL, javaScriptEnabled });
    const page = await context.newPage();
    const sent = await caught(page, '**/apps/plant-diary/sharing');
    await page.goto('/gallery/apps-sharing');
    await panel(page).getByRole('button', { name: 'Add Noor Lindqvist' }).click();
    await expect(page.getByText('sent')).toBeVisible();
    expect(values(sent[0])).toEqual({ change: 'add', from: 'apps', who: 'id-noor' });
    await context.close();
  });
}

test('one types at once, and nothing lies over the panel until then', async ({ page }) => {
  await page.goto('/gallery/sharing-suggested');
  await expect(page.getByLabel('Add someone')).toBeFocused();
  await expect(page.getByRole('listbox')).toBeHidden();
  await page.keyboard.type('ville');
  await expect(page.getByRole('option')).toHaveCount(1);
});

test('the link is copied without showing it', async ({ browser, baseURL, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium lets a test read the clipboard');
  const context = await browser.newContext({ baseURL, permissions: ['clipboard-read', 'clipboard-write'] });
  const page = await context.newPage();
  await page.goto('/gallery/sharing-suggested');
  await page.getByRole('button', { name: 'Copy link' }).click();
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toMatch(/^https:\/\/apps\.example\.com\/join\/plant-diary\/\w+$/);
  await context.close();
});

test('without the script, the link can be read', async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL, javaScriptEnabled: false });
  const page = await context.newPage();
  await page.goto('/gallery/sharing-suggested');
  await expect(page.getByText('https://apps.example.com/join/plant-diary/')).toBeVisible();
  await context.close();
});

for (const [name, back] of [['sharing-suggested', /\/apps\/plant-diary$/], ['apps-sharing', /\/#app-plant-diary$/]]) {
  for (const how of ['the cross', 'a click beside it', 'Escape']) {
    test(`${name}: ${how} closes it`, async ({ page }) => {
      await caught(page, (url) => url.pathname === '/' || url.pathname === '/apps/plant-diary');
      await page.goto(`/gallery/${name}`);
      await expect(panel(page)).toBeVisible();
      if (how === 'the cross') await page.getByRole('link', { name: 'Close' }).click();
      else if (how === 'Escape') {
        await page.keyboard.type('ben');
        await page.keyboard.press('Escape'); // closes the list
        await expect(page.getByRole('listbox')).toBeHidden();
        await expect(panel(page)).toBeVisible();
        await page.getByLabel('Add someone').fill('');
        await expect(page.getByRole('listbox')).toBeVisible();
        await page.keyboard.press('Escape'); // the list again, which shows everyone
        await expect(page.getByRole('listbox')).toBeHidden();
        await expect(panel(page)).toBeVisible();
        await page.keyboard.press('Escape');
      } else await page.mouse.click(5, 300);
      await expect(page).toHaveURL(back);
    });
  }
}

for (const name of ['sharing-suggested', 'apps-sharing', 'apps-sharing-at-the-edge', 'awful-sharing']) {
  test(`${name}: all of the panel can be reached`, async ({ page }) => {
    for (const viewport of [{ width: 320, height: 568 }, { width: 390, height: 844 }, { width: 768, height: 900 }, { width: 1280, height: 900 }]) {
      await page.setViewportSize(viewport);
      await page.goto(`/gallery/${name}`);
      const box = await page.getByRole('dialog').boundingBox();
      expect(box.x, `${viewport.width}`).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width, `${viewport.width}`).toBeLessThanOrEqual(viewport.width);
      await page.getByText('Good to know').click();
      await page.locator('.sheet .facts li').last().scrollIntoViewIfNeeded();
      await expect(page.locator('.sheet .facts li').last()).toBeInViewport();
    }
  });
}

test('without a link yet, the same button makes one and copies it', async ({ browser, baseURL, browserName }) => {
  test.skip(browserName !== 'chromium', 'only Chromium lets a test read the clipboard');
  const context = await browser.newContext({ baseURL, permissions: ['clipboard-read', 'clipboard-write'] });
  const page = await context.newPage();
  const sent = [];
  await page.route('**/apps/plant-diary/invite', (route) => { sent.push(values(route.request())); return route.fulfill({ contentType: 'text/plain', body: 'https://apps.example.com/join/plant-diary/made' }); });
  await page.goto('/gallery/apps-sharing-no-link');
  await expect(page.getByRole('button', { name: 'End the link' })).toBeHidden();
  await expect(page.getByText('No active link')).toBeVisible();
  await expect(page.getByText(/^Active/)).toBeHidden();
  await expect(page.locator('.linked')).toBeHidden();
  await page.getByRole('button', { name: 'Copy link' }).click();
  await expect(page.getByRole('button', { name: 'Copied' })).toBeVisible();
  expect(sent).toEqual([{ change: 'make', from: 'apps', as: 'text' }]);
  expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('https://apps.example.com/join/plant-diary/made');
  await expect(page.getByRole('button', { name: 'End the link' })).toBeVisible();
  await expect(page.getByText('Active, 38 more people can join')).toBeVisible();
  await expect(page.getByText('No active link')).toBeHidden();
  await expect(page.locator('.linked')).toBeVisible();
  await context.close();
});

for (const why of ['it can’t be copied', 'it can’t be made', 'there is no script']) {
  test(`if ${why}, the form is sent as ever`, async ({ browser, baseURL }) => {
    const context = await browser.newContext({ baseURL, javaScriptEnabled: why !== 'there is no script' });
    const page = await context.newPage();
    if (why === 'it can’t be copied') await page.addInitScript(() => { navigator.clipboard.write = () => Promise.reject(new Error('no')); });
    await page.route('**/apps/plant-diary/invite', (route) => (values(route.request()).as
      ? route.fulfill({ status: why === 'it can’t be made' ? 400 : 200, contentType: 'text/plain', body: 'https://x.example' })
      : route.fulfill({ body: `sent ${values(route.request()).change}` })));
    await page.goto('/gallery/sharing-no-link');
    await page.getByRole('button', { name: 'Copy link' }).click();
    await expect(page.getByText('sent make')).toBeVisible();
    await context.close();
  });
}
