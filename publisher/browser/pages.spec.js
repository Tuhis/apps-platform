// What holds for every page of the gallery. What only one page does is in a
// file of its own.
import AxeBuilder from '@axe-core/playwright';
import { expect, test } from '@playwright/test';
import { execFileSync } from 'node:child_process';

// Tests are made before the gallery runs, so the names come from the program.
const names = execFileSync('go', ['run', './gallery', '-names'], { cwd: '..', encoding: 'utf8' }).trim().split('\n');

const sizes = { phone: { width: 390, height: 844 }, narrow: { width: 320, height: 640 }, computer: { width: 1280, height: 900 } };
const sideways = (page) => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);

// Without this, the page that asks for a passkey would lead on.
const canHavePasskeys = () => { (window.PublicKeyCredential ??= class {}).isUserVerifyingPlatformAuthenticatorAvailable = async () => true; };

for (const name of names) {
  for (const javaScriptEnabled of [true, false]) {
    test(`${name}, ${javaScriptEnabled ? 'with' : 'without'} scripts`, async ({ browser, baseURL }, info) => {
      const context = await browser.newContext({ baseURL, javaScriptEnabled, reducedMotion: 'reduce' });
      await context.addInitScript(canHavePasskeys);
      const page = await context.newPage();
      const wrong = [];
      page.on('console', (m) => ['error', 'warning'].includes(m.type()) && wrong.push(m.text()));
      page.on('pageerror', (e) => wrong.push(String(e)));
      page.on('requestfailed', (r) => wrong.push(`${r.url()} failed`));
      page.on('response', (r) => r.status() >= 400 && wrong.push(`${r.url()}: ${r.status()}`));
      await page.goto(`/gallery/${name}`, { waitUntil: 'load' });
      await page.evaluate(() => document.fonts.ready);
      expect(await page.evaluate(() => document.fonts.check('16px Figtree') && document.fonts.check('700 16px Gabarito')), 'fonts').toBe(true);
      for (const [size, viewport] of Object.entries(sizes)) {
        await page.setViewportSize(viewport);
        expect(await sideways(page), `${size}: scrolls sideways`).toBeLessThanOrEqual(0);
        const small = await page.evaluate(() => [...document.querySelectorAll('a, button, input, textarea, select, summary')]
          // A link inside a sentence may be as high as its line.
          .filter((e) => e.checkVisibility() && !e.closest('h1, h2, p, .skip, dd, figure, table, label'))
          .map((e) => [e.outerHTML.slice(0, 80), e.getBoundingClientRect()])
          .filter(([, r]) => r.width < 43.5 || r.height < 43.5).map(([e, r]) => `${e} ${r.width}x${r.height}`));
        expect(small, `${size}: too small to touch`).toEqual([]);
        // Its rules look at the page, not at the browser, so WebKit is asked once.
        const webkit = info.project.name === 'webkit';
        if (!javaScriptEnabled || (webkit && size !== 'phone')) continue;
        for (const colorScheme of webkit ? ['light'] : ['light', 'dark']) {
          await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
          const found = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice']).setLegacyMode().analyze();
          expect(found.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(' ')}`), `${size}, ${colorScheme}`).toEqual([]);
          if (info.project.name === 'chromium' && size !== 'narrow') {
            await info.attach(`${name}-${size}-${colorScheme}`, { body: await page.screenshot({ fullPage: true }), contentType: 'image/png' });
          }
        }
      }
      expect(wrong).toEqual([]);
      await context.close();
    });
  }

  test(`${name}, twice as large and with forced colours`, async ({ browser, baseURL }) => {
    const context = await browser.newContext({ baseURL, viewport: sizes.computer, forcedColors: 'active' });
    await context.addInitScript(canHavePasskeys);
    const page = await context.newPage();
    await page.goto(`/gallery/${name}`);
    // Text alone at 200 %, which the sizes in rem follow.
    await page.evaluate(() => { document.documentElement.style.fontSize = '200%'; });
    await page.evaluate(() => document.fonts.ready);
    expect(await sideways(page)).toBeLessThanOrEqual(0);
    // Nothing is cut off.
    const cut = await page.evaluate(() => [...document.querySelectorAll('main *')]
      .filter((e) => ['hidden', 'clip'].includes(getComputedStyle(e).overflowX) && !e.matches('.unseen, svg, svg *') && e.scrollWidth > e.clientWidth + 1).map((e) => e.outerHTML.slice(0, 80)));
    expect(cut).toEqual([]);
    await context.close();
  });
}

test('the keyboard gets past the menu, and to one’s account', async ({ page, browserName }) => {
  const tab = browserName === 'webkit' ? 'Alt+Tab' : 'Tab'; // Safari's way to reach links
  await page.goto('/gallery/refused');
  await page.keyboard.press(tab);
  await expect(page.locator('.skip')).toBeFocused();
  await expect(page.locator('.skip')).toBeInViewport();
  await page.keyboard.press('Enter');
  await page.keyboard.press(tab);
  await expect(page.locator('main a').first()).toBeFocused();
  await page.locator('.account summary').focus();
  await page.keyboard.press('Enter');
  await expect(page.getByRole('link', { name: 'Sign out' })).toBeVisible();
});

test('the browser refuses a script and markup from text', async ({ page }) => {
  await page.goto('/gallery/refused');
  const ran = await page.evaluate(() => new Promise((done) => {
    const s = document.createElement('script');
    try { s.textContent = 'window.ran = 1'; document.head.append(s); } catch { /* Trusted Types */ }
    setTimeout(() => done(!!window.ran), 50);
  }));
  expect(ran).toBe(false);
  expect(await page.evaluate(() => { try { document.body.innerHTML = '<b>x</b>'; return 'written'; } catch { return 'refused'; } })).toBe('refused');
});
