import { expect, test } from '@playwright/test';

for (const name of ['secret', 'secret-replace', 'secret-remove', 'secret-saved']) {
  test(`${name} fits on a phone’s screen`, async ({ page }) => {
    // What is left of a phone's screen below the browser's own bars.
    await page.setViewportSize({ width: 390, height: 720 });
    await page.goto(`/gallery/${name}`);
    await page.evaluate(() => document.fonts.ready);
    const [last, menu] = await page.evaluate(() => [(document.querySelector('.facts') || document.querySelector('main')).getBoundingClientRect().bottom, document.querySelector('.menu').getBoundingClientRect().top]);
    expect(last).toBeLessThanOrEqual(menu);
  });
}

test('the field shows what is typed, and keeps password managers out', async ({ page }) => {
  await page.goto('/gallery/secret');
  const field = page.getByLabel('Value');
  await field.fill('sk-1234');
  await expect(field).toBeVisible();
  expect(await field.evaluate((e) => [e.tagName, e.autocomplete, e.spellcheck, 'data-1p-ignore' in e.attributes, e.dataset.lpignore])).toEqual(['TEXTAREA', 'off', false, true, 'true']);
  await expect(page.locator('form button')).toHaveCount(1);
  await expect(page.getByRole('button', { name: 'Save and restart the app' })).toHaveAccessibleDescription(/half a minute/);
});

test('a script put on the page on purpose doesn’t run', async ({ page }) => {
  await page.route('**/gallery/secret', async (route) => {
    const answer = await route.fetch(); // with its policy
    await route.fulfill({ response: answer, body: (await answer.text()).replace('</main>', '<script>window.ran = 1</script><script src="/evil.js"></script><b onclick="window.ran = 1">x</b></main>') });
  });
  let asked = false;
  await page.route('**/evil.js', (route) => { asked = true; return route.fulfill({ contentType: 'text/javascript', body: 'window.ran = 1' }); });
  await page.goto('/gallery/secret');
  await page.locator('main b').last().click();
  expect(await page.evaluate(() => window.ran)).toBeUndefined();
  expect(asked).toBe(false);
});
