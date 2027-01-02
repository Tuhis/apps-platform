// What both tests do with a page.
import AxeBuilder from '@axe-core/playwright';
import { expect } from '@playwright/test';
import { writeFileSync } from 'node:fs';

export const sizes = { phone: { width: 390, height: 844 }, narrow: { width: 320, height: 640 }, computer: { width: 1280, height: 900 } };

// keep puts a picture into the report, and into a folder if there is one for it.
async function keep(info, name, body) {
  await info.attach(name, { body, contentType: 'image/png' });
  if (process.env.E2E_PICTURES) writeFileSync(`${process.env.E2E_PICTURES}/${name}.png`, body);
}

// look checks a page of the login's as pages.spec.js does the console's.
export async function look(page, info, name) {
  await page.evaluate(() => document.fonts.ready);
  expect(await page.evaluate(() => document.fonts.check('16px Figtree') && document.fonts.check('700 16px Gabarito')), 'fonts').toBe(true);
  for (const [size, viewport] of Object.entries(sizes)) {
    await page.setViewportSize(viewport);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), `${name}, ${size}: scrolls sideways`).toBeLessThanOrEqual(0);
    const small = await page.evaluate(() => [...document.querySelectorAll('a, button, input:not([type=checkbox]), label:has([type=checkbox])')]
      .filter((e) => e.checkVisibility() && e.getBoundingClientRect().height < 43.5).map((e) => e.outerHTML.slice(0, 100)));
    expect(small, `${name}, ${size}: too small to touch`).toEqual([]);
    for (const colorScheme of ['light', 'dark']) {
      await page.emulateMedia({ colorScheme, reducedMotion: 'reduce' });
      if (size === 'phone') {
        const found = await new AxeBuilder({ page }).withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa']).analyze();
        // Keycloak's label for the name that can't be changed points nowhere. Only a template could fix it.
        const wrong = found.violations.map((v) => `${v.id}: ${v.nodes.map((n) => n.target).join(' ')}`).filter((v) => v !== 'label: #kc-attempted-username');
        expect(wrong, `${name}, ${colorScheme}`).toEqual([]);
      }
      if (size !== 'narrow') await keep(info, `${name}-${size}-${colorScheme}`, await page.screenshot({ fullPage: true }));
    }
  }
  await page.emulateMedia({ colorScheme: 'light' });
  await page.setViewportSize(sizes.phone);
}

export const title = (page, text) => expect(page.getByRole('heading', { level: 1 })).toHaveText(text);

// The login's button does nothing until its scripts are there, and a test is faster than they are.
export async function addIt(page) {
  await title(page, 'Add a passkey.');
  await page.waitForLoadState('load');
  await page.getByRole('button', { name: 'Add it' }).click();
}
