// The script (../internal/console/scripts/console.js), on the gallery's page
// for it. With "of", a test has a state of its own that it can change.
import { expect, test } from '@playwright/test';

const set = (request, of, is) => request.post(`/gallery/state?of=${of}&is=${is}`);
const mine = (info) => `${info.project.name}-${info.testId}-${info.retry}`;
const mark = (page) => page.evaluate(() => { window.before = true; });
const reloaded = (page) => page.waitForFunction(() => !window.before && document.readyState === 'complete', null, { timeout: 10_000 });

// counted has the number of times that the page has asked, and next moves the
// page's clock until it asks once more. The next wait starts only when the
// answer is there, so one long step could miss it.
function counting(page) {
  const counted = { sent: 0, asked: 0 };
  page.on('request', (r) => { if (r.url().includes('/gallery/state')) counted.sent++; });
  // Once it is answered: a test that changes the answer next would change this one.
  page.on('response', (r) => { if (r.url().includes('/gallery/state')) counted.asked++; });
  counted.next = async (step) => {
    const before = counted.asked;
    await expect.poll(async () => {
      if (counted.asked === before) await page.clock.runFor(step);
      return counted.asked;
    }, { intervals: [200], timeout: 30_000 }).toBe(before + 1);
  };
  return counted;
}

test('a change shows within 10 seconds, and what was open stays open', async ({ page, request }, info) => {
  const of = mine(info);
  await set(request, of, 'a');
  await page.goto(`/gallery/script?of=${of}&busy`);
  await mark(page);
  await page.getByText('More').click();
  await set(request, of, 'b');
  await reloaded(page);
  expect(await page.locator('main').getAttribute('data-state')).toBe('b');
  await expect(page.getByText('This stays open.')).toBeVisible();
});

test('nothing loads again while a field has text in it', async ({ page, request }, info) => {
  const of = mine(info);
  await set(request, of, 'a');
  await page.clock.install();
  await page.goto(`/gallery/script?of=${of}&busy`);
  await mark(page);
  await page.getByLabel('Something typed').fill('half a sent');
  await set(request, of, 'b');
  const counted = counting(page);
  for (let i = 0; i < 3; i++) await counted.next(2000);
  await page.waitForTimeout(500); // for the last answer
  expect(await page.evaluate(() => window.before)).toBe(true);
  await expect(page.getByLabel('Something typed')).toHaveValue('half a sent');
  await page.getByLabel('Something typed').fill('');
  await page.clock.runFor(5000);
  await reloaded(page);
});

test('it asks every minute when nothing is under way, and stops after three failures', async ({ page, request }, info) => {
  const of = mine(info);
  await set(request, of, 'a');
  await page.clock.install();
  await page.goto(`/gallery/script?of=${of}`);
  await mark(page);
  const counted = counting(page);
  await page.clock.runFor(50_000);
  expect(counted.sent).toBe(0);
  await counted.next(20_000);
  // One that works starts the count again.
  await set(request, of, 'broken');
  await counted.next(20_000);
  await counted.next(20_000);
  await set(request, of, 'a');
  await counted.next(20_000);
  await set(request, of, 'broken');
  for (let i = 0; i < 3; i++) await counted.next(20_000);
  await page.waitForTimeout(500);
  await set(request, of, 'b');
  for (let i = 0; i < 6; i++) {
    await page.clock.runFor(60_000);
    await page.waitForTimeout(100);
  }
  await page.evaluate(() => document.dispatchEvent(new Event('visibilitychange')));
  await page.waitForTimeout(500);
  expect(counted.sent).toBe(7);
  expect(await page.evaluate(() => window.before)).toBe(true);
});

test('a page that nobody looks at doesn’t ask', async ({ page, request }, info) => {
  const of = mine(info);
  await set(request, of, 'a');
  await page.clock.install();
  await page.goto(`/gallery/script?of=${of}&busy`);
  await mark(page);
  const look = (hidden) => page.evaluate((h) => {
    Object.defineProperty(document, 'hidden', { configurable: true, get: () => h });
    document.dispatchEvent(new Event('visibilitychange'));
  }, hidden);
  const counted = counting(page);
  await look(true);
  await set(request, of, 'b');
  await page.clock.runFor(60_000);
  expect(counted.sent).toBe(0);
  await look(false); // and then at once
  await reloaded(page);
});

test.describe('in Helsinki', () => {
  test.use({ timezoneId: 'Europe/Helsinki' });
  const times = (page) => page.locator('main time').allTextContents();

  test('times are right in winter and in summer', async ({ page }) => {
    await page.clock.setFixedTime('2026-12-30T12:00:00Z');
    await page.goto('/gallery/script'); // 22:30 and 21:30 UTC on the 15th
    expect(await times(page)).toEqual(['16 Jan 2026, 00:30', '16 Jul 2026, 00:30']);
  });

  test('times near now are told in words, by the person’s own days', async ({ page }) => {
    for (const [now, winter] of [['2026-01-15T22:30:20Z', 'just now'], ['2026-01-15T22:31:20Z', '1 minute ago'], ['2026-01-15T23:29:00Z', '59 minutes ago'],
      ['2026-01-16T21:59:00Z', 'today at 00:30'], ['2026-01-16T22:00:00Z', 'yesterday at 00:30'], ['2026-01-17T22:00:00Z', '16 Jan 2026, 00:30']]) {
      await page.clock.setFixedTime(now);
      await page.goto('/gallery/script');
      expect((await times(page))[0], now).toBe(winter);
    }
  });

  test('yesterday is right after a day of 23 hours', async ({ page }) => {
    await page.route('**/gallery/script', async (route) => {
      const answer = await route.fetch();
      // The clocks went forward on the 29th, at 03:00.
      await route.fulfill({ response: answer, body: (await answer.text()).replace('2026-01-15T22:30:00Z', '2026-03-28T22:30:00Z').replace('2026-07-15T21:30:00Z', '2026-03-28T21:30:00Z') });
    });
    await page.clock.setFixedTime('2026-03-29T21:10:00Z'); // 00:10 on the 30th
    await page.goto('/gallery/script');
    expect(await times(page)).toEqual(['yesterday at 00:30', '28 Mar 2026, 23:30']);
  });
});

// slow makes the page's forms take so long, and tells what happens to a button
// before the next page: the class is noted where that page can read it.
const slow = (page, of, takes) => page.evaluate(([of, takes]) => {
  sessionStorage.removeItem('changed');
  for (const f of document.querySelectorAll('form')) f.action = `/gallery/slow?of=${of}&takes=${takes}`;
  new MutationObserver(() => sessionStorage.setItem('changed', 'yes')).observe(document.querySelector('main'), { subtree: true, childList: true, characterData: true, attributes: true });
}, [of, takes]);
// Without waiting for the next page.
const press = (page, name) => page.getByRole('button', { name }).click({ noWaitAfter: true });

test('a form that is answered quickly changes nothing on the page', async ({ page }, info) => {
  await page.goto('/gallery/script');
  await slow(page, mine(info), '200ms');
  await press(page, 'Save it');
  await expect(page.getByText('sent main, 1')).toBeVisible();
  expect(await page.evaluate(() => sessionStorage.getItem('changed'))).toBe(null);
});

// What the page looks like while the browser waits for the answer. It is one
// script in the page, as Playwright itself would wait for the next page.
// "then" is what one does after that: press again, or stop it.
const during = (page, name, then) => page.evaluate(async ([name, then]) => {
  const look = () => {
    const b = document.querySelector('button.sending');
    return b && { name: b.textContent, animation: getComputedStyle(b, '::after').animationName, said: document.querySelector('body > [role=status]').textContent };
  };
  const boxes = () => JSON.stringify([...document.querySelectorAll('main button, main .card')].map((e) => { const r = e.getBoundingClientRect(); return [r.x, r.y, r.width, r.height]; }));
  const button = [...document.querySelectorAll('button')].find((b) => b.textContent === name);
  const before = boxes();
  button.click();
  const first = look();
  await new Promise((done) => { setTimeout(done, 1500); });
  const seen = { first, later: look(), moved: boxes() !== before };
  if (then === 'press') button.click();
  if (then === 'stop') {
    stop();
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }));
    seen.stopped = look();
  }
  return seen;
}, [name, then]);

for (const [name, sent] of [['Save it', 'main'], ['Remove', 'small']]) {
  test(`a form that takes long says so in its button, where nothing moves: ${name}`, async ({ page }, info) => {
    await page.goto('/gallery/script');
    await slow(page, mine(info), '4s');
    expect(await during(page, name, 'press')).toEqual({ first: null, later: { name, animation: 'turn', said: 'Still working on it' }, moved: false });
    await expect(page.getByText(`sent ${sent}, 1`)).toBeVisible(); // pressing again didn't send it twice
  });
}

test('the answer to a form isn’t dropped when something else changes meanwhile', async ({ page, request }, info) => {
  const of = mine(info);
  await set(request, of, 'a');
  await page.goto(`/gallery/script?of=${of}&busy`);
  await slow(page, of, '7s');
  await press(page, 'Save it');
  await set(request, of, 'b'); // asked for every 5 seconds
  await expect(page.getByText('sent main, 1')).toBeVisible({ timeout: 12_000 });
});

test('a form that one has stopped can be sent again', async ({ page }, info) => {
  await page.goto('/gallery/script');
  await slow(page, mine(info), '4s');
  expect(await during(page, 'Save it', 'stop')).toMatchObject({ later: { name: 'Save it' }, stopped: null });
  await expect(page.locator('body > [role=status]')).toHaveText('');
  await press(page, 'Save it');
  await expect(page.getByText('sent main, 2')).toBeVisible();
});

test.describe('with less motion', () => {
  test.use({ contextOptions: { reducedMotion: 'reduce' } });
  test('nothing turns', async ({ page }, info) => {
    await page.goto('/gallery/script');
    await slow(page, mine(info), '4s');
    expect(await during(page, 'Save it')).toMatchObject({ later: { animation: 'breathe' } });
  });
});

test('copying', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: async (t) => { if (window.refuse) throw new Error('no'); window.copied = t; } } });
  });
  await page.goto('/gallery/script');
  const button = page.getByRole('button', { name: 'Copy' });
  await button.click();
  await expect(page.locator('.copy')).toHaveText('Copied');
  const command = 'claude plugin marketplace add Tuhis/apps-platform\nclaude plugin install ioio-vibe@ioio-vibe';
  expect(await page.evaluate(() => window.copied)).toBe(command);
  await expect(button).toBeVisible({ timeout: 5000 });
  await page.evaluate(() => { window.refuse = true; });
  await button.click();
  await expect(page.locator('.copy')).toHaveText('Selected, now copy it');
  expect(await page.evaluate(() => getSelection().toString().trim())).toBe(command);
});

test('a chart is read with the mouse and the arrow keys', async ({ page }) => {
  await page.goto('/gallery/script');
  const chart = page.locator('svg[data-chart]');
  const reading = page.locator('.reading');
  await chart.scrollIntoViewIfNeeded();
  const box = await chart.boundingBox();
  await page.mouse.move(box.x + box.width * 0.35, box.y + 20);
  await expect(reading).toHaveText('03:00 UTC: highest 103 MB, average 53 MB');
  await page.mouse.move(box.x + box.width * 0.75, box.y + 90);
  await expect(reading).toHaveText(/^07:00/);
  await expect(page.locator('rect.chosen')).toHaveCount(1);
  await expect(reading).toHaveAttribute('role', 'status');
  await chart.focus();
  for (const [key, want] of [['ArrowLeft', /^06:00/], ['ArrowRight', /^07:00/], ['Home', /^00:00/], ['ArrowLeft', /^00:00/], ['End', /^09:00/], ['ArrowRight', /^09:00/]]) {
    await page.keyboard.press(key);
    await expect(reading, key).toHaveText(want);
  }
});

test('a chart that gets the focus by keyboard says its newest value', async ({ page, browserName }) => {
  await page.goto('/gallery/script');
  await page.locator('.copy').focus();
  await page.keyboard.press(browserName === 'webkit' ? 'Alt+Tab' : 'Tab');
  await expect(page.locator('svg[data-chart]')).toBeFocused();
  await expect(page.locator('.reading')).toHaveText(/^09:00/);
});

test('a chart is read with a finger', async ({ browser, baseURL }) => {
  const context = await browser.newContext({ baseURL, hasTouch: true, viewport: { width: 390, height: 844 } });
  const page = await context.newPage();
  await page.goto('/gallery/script');
  const chart = page.locator('svg[data-chart]');
  await chart.scrollIntoViewIfNeeded();
  const box = await chart.boundingBox();
  await page.touchscreen.tap(box.x + box.width * 0.25, box.y + 60);
  await expect(page.locator('.reading')).toHaveText(/^02:00/);
  expect(await chart.evaluate((e) => getComputedStyle(e).touchAction)).toBe('pan-y');
  await context.close();
});

test('what others wrote is read out as text', async ({ page }) => {
  await page.goto('/gallery/awful-script');
  await page.locator('svg[data-chart]').focus();
  await page.keyboard.press('End');
  await expect(page.locator('.reading')).toContainText('<script>alert(1)</script>');
  await expect(page.locator('.reading > *')).toHaveCount(0);
});

test('the browser refuses HTML from a script, also where ours runs', async ({ page }) => {
  await page.goto('/gallery/script');
  await expect(page.locator('.copy')).toBeVisible(); // ours has run
  const results = await page.evaluate(() => {
    const tries = {
      innerHTML: () => { document.querySelector('main').innerHTML = '<b>x</b>'; },
      insertAdjacentHTML: () => document.body.insertAdjacentHTML('beforeend', '<b>x</b>'),
      write: () => document.write('<b>x</b>'),
      parse: () => new DOMParser().parseFromString('<b>x</b>', 'text/html'),
      source: () => { document.createElement('script').src = '/x.js'; },
      policy: () => trustedTypes.createPolicy('mine', { createHTML: (s) => s }),
    };
    return Object.entries(tries).map(([name, f]) => { try { f(); return `${name} worked`; } catch { return 'refused'; } });
  });
  expect(results).toEqual(Array(6).fill('refused'));
});

for (const name of ['secret', 'refused', 'no-access']) {
  test(`${name} loads no script`, async ({ page }) => {
    const asked = [];
    page.on('request', (r) => { if (r.resourceType() === 'script' || r.url().includes('.js') || r.url().includes('state')) asked.push(r.url()); });
    const answer = await page.goto(`/gallery/${name}`);
    await page.waitForLoadState('networkidle');
    expect(asked).toEqual([]);
    expect(await page.locator('script').count()).toBe(0);
    expect(answer.headers()['content-security-policy']).not.toMatch(/script-src|connect-src/);
  });
}

for (const [what, can] of Object.entries({ 'on this device': async () => false, 'at all': undefined, 'and fails when asked': async () => { throw new Error('no'); } })) {
  test(`nobody is asked for a passkey whose browser can have none ${what}`, async ({ page }) => {
    await page.route('https://plant-diary.apps.example.com/**', (r) => r.fulfill({ contentType: 'text/html', body: 'The app' }));
    await page.addInitScript(`window.PublicKeyCredential = ${can && `{ isUserVerifyingPlatformAuthenticatorAvailable: ${can} }`}`);
    await page.goto('/gallery/first-passkey').catch(() => {}); // it may have left before it was there
    await expect(page).toHaveURL('https://plant-diary.apps.example.com/');
  });
}
