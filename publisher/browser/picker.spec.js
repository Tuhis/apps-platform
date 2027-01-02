// Finding whom to add as a guest, with the script and without.
import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';

const people = (page) => page.locator('.picker .people button:visible');
const names = (page) => page.locator('.picker .people button:visible > span:not(.face, .go)');
const marks = (page) => page.locator('.picker mark:visible');
const field = (page) => page.getByLabel('Add someone');
const list = (page) => page.getByRole('listbox');

// What a form sends instead of leaving the gallery.
async function caught(page, where = '**/apps/plant-diary/sharing*') {
  const sent = [];
  await page.route(where, (route) => { sent.push(route.request()); return route.fulfill({ body: 'sent' }); });
  return sent;
}
const values = (request) => Object.fromEntries(new URLSearchParams(request.postData()));

test('the list drops down, follows what one types, and marks it', async ({ page }) => {
  await page.goto('/gallery/sharing-many');
  await expect(page.getByRole('button', { name: 'Search' })).toHaveCount(0);
  await expect(list(page)).toBeHidden();
  const before = await page.evaluate(() => document.documentElement.scrollHeight);
  await field(page).click();
  await expect(list(page)).toBeVisible();
  await expect(field(page)).toHaveAttribute('aria-expanded', 'true');
  expect(await page.evaluate(() => document.documentElement.scrollHeight), 'nothing moves').toBe(before);
  await expect(people(page)).toHaveCount(7);
  await field(page).fill('mak');
  await expect(names(page)).toHaveText(['Kaarina Mäkinen (kaarina-from-next-door)', 'Sam Mäkelä (smakela)', 'Ville Makkonen (ville)']);
  await expect(marks(page)).toHaveText(['Mäk', 'Mäk', 'mak', 'Mak']);
  expect(await marks(page).first().evaluate((e) => Number(getComputedStyle(e).fontWeight))).toBeGreaterThanOrEqual(700);
  await expect(page.locator('.picker [role=status]')).toHaveText('3 people match.');
  await field(page).fill('VILLE mak');
  await expect(names(page)).toHaveText(['Ville Makkonen (ville)']);
  await field(page).fill('nobody');
  await expect(people(page)).toHaveCount(0);
  await expect(page.locator('.picker .none')).toBeVisible();
  await field(page).fill('');
  await expect(people(page)).toHaveCount(7);
  await expect(marks(page)).toHaveCount(0);
});

for (const [name, where, id] of [['sharing-many', '**/apps/plant-diary/sharing*', 'id-sam'], ['operator-sharing', '**/operator/apps/bird-count/access*', null]]) {
  test(`${name}: one tap adds`, async ({ browser, baseURL }) => {
    const context = await browser.newContext({ baseURL, viewport: { width: 390, height: 844 }, hasTouch: true });
    const page = await context.newPage();
    const sent = await caught(page, where);
    await page.goto(`/gallery/${name}`);
    await field(page).tap();
    await field(page).fill('sam mak');
    const row = people(page);
    await expect(row).toHaveCount(1);
    const who = await row.getAttribute('value');
    await row.tap();
    await expect(page.getByText('sent')).toBeVisible();
    expect(sent.length).toBe(1);
    expect(sent[0].method()).toBe('POST');
    expect(values(sent[0])).toEqual({ change: 'add', who });
    if (id) expect(who).toBe('id-sam');
    await context.close();
  });
}

test('with the keyboard alone', async ({ page }) => {
  const sent = await caught(page);
  await page.goto('/gallery/sharing-many');
  await field(page).focus();
  await page.keyboard.type('mak');
  await page.keyboard.press('Enter'); // there are three, and none is chosen
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await expect(page.getByRole('option', { selected: true })).toContainText('Sam');
  expect(await field(page).getAttribute('aria-activedescendant')).toBe(await page.getByRole('option', { selected: true }).getAttribute('id'));
  await page.keyboard.press('ArrowUp');
  await page.keyboard.press('ArrowUp');
  await expect(page.getByRole('option', { selected: true })).toContainText('Ville');
  await page.keyboard.press('Escape');
  await expect(list(page)).toBeHidden();
  await expect(field(page)).toHaveValue('mak');
  await page.keyboard.press('Enter'); // whom one no longer sees isn't added
  await expect(list(page)).toBeVisible();
  expect(sent).toEqual([]);
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(page.getByText('sent')).toBeVisible();
  expect(values(sent[0])).toEqual({ change: 'add', who: 'id-kaarina' });
});

test('the phone’s own Search key adds nobody at once', async ({ page }) => {
  const sent = await caught(page);
  await page.goto('/gallery/sharing-many');
  await field(page).fill('ville');
  await field(page).press('Enter');
  await expect(page.getByRole('option', { selected: true })).toContainText('Ville'); // only chosen
  expect(sent).toEqual([]);
  await field(page).press('Enter');
  await expect(page.getByText('sent')).toBeVisible();
  expect(values(sent[0]).who).toBe('id-ville');
});

test('it closes when one goes elsewhere', async ({ page }) => {
  await page.goto('/gallery/sharing-many');
  await field(page).click();
  await expect(list(page)).toBeVisible();
  await page.getByRole('heading', { name: 'Share plant-diary' }).click();
  await expect(list(page)).toBeHidden();
});

for (const name of ['sharing-many', 'operator-sharing', 'awful-sharing']) {
  test(`${name}: the open list fits, and axe finds nothing`, async ({ page }) => {
    for (const width of [320, 1280]) {
      await page.setViewportSize({ width, height: 700 });
      await page.goto(`/gallery/${name}`);
      await field(page).focus();
      await page.keyboard.press('ArrowDown');
      expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(0);
      const found = await new AxeBuilder({ page }).setLegacyMode().withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice']).analyze();
      expect(found.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(' ')}`)).toEqual([]);
    }
  });
}

test('hostile names stay text', async ({ page }) => {
  await page.goto('/gallery/awful-sharing');
  await field(page).focus();
  const before = await names(page).first().textContent();
  await field(page).fill('script');
  await expect(marks(page).first()).toHaveText('script');
  expect(await names(page).first().textContent()).toBe(before);
  await expect(page.locator('.picker script')).toHaveCount(0);
});

test('without the script, the server searches', async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL, javaScriptEnabled: false });
  const page = await context.newPage();
  const sent = await caught(page);
  await page.goto('/gallery/sharing-found');
  await expect(names(page)).toHaveText(['Kaarina Mäkinen (kaarina-from-next-door)', 'Sam Mäkelä (smakela)', 'Ville Makkonen (ville)']);
  await expect(marks(page)).toHaveText(['Mäk', 'Mäk', 'mak', 'Mak']);
  await page.getByRole('button', { name: /^Sam/ }).click();
  await expect(page.getByText('sent')).toBeVisible();
  expect(values(sent[0])).toEqual({ change: 'add', who: 'id-sam' });
  await page.goto('/gallery/sharing-many');
  await expect(people(page)).toHaveCount(7);
  await field(page).fill('kim');
  await page.getByRole('button', { name: 'Search' }).click();
  await expect(page.getByText('sent')).toBeVisible();
  expect(sent[1].method()).toBe('GET');
  expect(new URL(sent[1].url()).search).toBe('?find=kim');
  await context.close();
});

test('if the script never arrives, Enter still searches', async ({ page }) => {
  const sent = await caught(page);
  await page.route('**/*.js', (route) => route.abort());
  await page.goto('/gallery/sharing-many');
  await field(page).fill('kim');
  await field(page).press('Enter');
  await expect(page.getByText('sent')).toBeVisible();
  expect(new URL(sent[0].url()).search).toBe('?find=kim');
  await page.goto('/gallery/sharing-found');
  await expect(people(page)).toHaveCount(3);
});

for (const name of ['sharing-many', 'operator-sharing']) {
  test(`${name}: a guest’s name has the row, and not the picture`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto(`/gallery/${name}`);
    for (const face of await page.locator('.share .face').all()) if (await face.isVisible()) expect((await face.boundingBox()).width).toBeLessThan(45);
  });
}
