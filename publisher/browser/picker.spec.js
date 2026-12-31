// Finding whom to add as a guest, with the script and without.
import { expect, test } from '@playwright/test';

const people = (page) => page.locator('.picker fieldset label:visible');
const marks = (page) => page.locator('.picker mark:visible');

test('the list follows what one types, and marks it', async ({ page }) => {
  await page.goto('/gallery/sharing-many');
  const field = page.getByLabel('Add someone');
  await expect(page.getByRole('button', { name: 'Search' })).toHaveCount(0);
  await expect(people(page)).toHaveCount(7);
  await field.fill('mak');
  await expect(people(page)).toHaveText(['Kaarina Mäkinen (kaarina-from-next-door)', 'Sam Mäkelä (smakela)', 'Ville Makkonen (ville)']);
  await expect(marks(page)).toHaveText(['Mäk', 'Mäk', 'mak', 'Mak']);
  expect(await marks(page).first().evaluate((e) => Number(getComputedStyle(e).fontWeight))).toBeGreaterThanOrEqual(700);
  await expect(page.getByRole('status')).toHaveText('3 people match.');
  await field.fill('VILLE mak'); // a last name first, or a username
  await expect(people(page)).toHaveText(['Ville Makkonen (ville)']);
  await field.fill('nobody');
  await expect(people(page)).toHaveCount(0);
  await expect(page.getByRole('status')).toHaveText('Nobody matches.');
  await expect(page.getByRole('button', { name: 'Add' })).toHaveCount(0);
  await field.fill('');
  await expect(people(page)).toHaveCount(7);
  await expect(marks(page)).toHaveCount(0);
});

test('nobody is added who isn’t shown', async ({ page }) => {
  await page.goto('/gallery/sharing-many');
  await page.getByLabel('Kim Korhonen').check();
  await page.getByLabel('Add someone').fill('kim');
  await expect(page.getByLabel('Kim Korhonen')).toBeChecked();
  await page.getByLabel('Add someone').fill('ville');
  await page.getByLabel('Add someone').fill('');
  await expect(page.locator('.picker :checked')).toHaveCount(0);
});

test('with the keyboard alone', async ({ page }) => {
  let sent;
  await page.route('**/apps/plant-diary/sharing*', (route) => { sent = route.request(); return route.fulfill({ body: 'sent' }); });
  await page.goto('/gallery/sharing-many');
  await page.getByLabel('Add someone').focus();
  await page.keyboard.type('mak');
  await page.keyboard.press('Enter'); // there are three
  await expect(page.locator('.picker :checked')).toHaveCount(0);
  await page.keyboard.type('k');
  await page.keyboard.press('Enter');
  await expect(page.getByLabel('Ville Makkonen')).toBeChecked();
  await expect(page.getByLabel('Ville Makkonen')).toBeFocused();
  expect(sent).toBe(undefined);
  await page.keyboard.press('Enter');
  await expect(page.getByText('sent')).toBeVisible();
  expect(sent.method()).toBe('POST');
  expect(new URLSearchParams(sent.postData()).get('who')).toBe('id-ville');
  expect(new URLSearchParams(sent.postData()).get('change')).toBe('add');
});

test('hostile names stay text', async ({ page }) => {
  await page.goto('/gallery/awful-sharing');
  const before = await people(page).first().textContent();
  await page.getByLabel('Add someone').fill('script');
  await expect(marks(page).first()).toHaveText('script');
  expect(await people(page).first().textContent()).toBe(before);
  await expect(page.locator('.picker script')).toHaveCount(0);
});

test('without the script, the server searches', async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL, javaScriptEnabled: false });
  const page = await context.newPage();
  let asked;
  await page.route('**/apps/plant-diary/sharing*', (route) => { asked = route.request(); return route.fulfill({ body: 'asked' }); });
  await page.goto('/gallery/sharing-found');
  await expect(people(page)).toHaveCount(3);
  await expect(marks(page)).toHaveText(['Mäk', 'Mäk', 'mak', 'Mak']);
  await page.getByLabel('Add someone').fill('kim');
  await page.getByLabel('Add someone').press('Enter');
  await expect(page.getByText('asked')).toBeVisible();
  expect(asked.method()).toBe('GET');
  expect(new URL(asked.url()).searchParams.get('find')).toBe('kim');
  await context.close();
});
