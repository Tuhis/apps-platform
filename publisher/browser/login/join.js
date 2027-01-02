// Somebody new, from an invite link to what it is for. All is real but the
// authenticator and the app: the publisher, its proxy, the registrar, the login and
// its theme.
import { expect, test } from '@playwright/test';
import { look, sizes, title } from './look.js';

const { E2E_APP: app, E2E_MANY: many, E2E_ONE: one, E2E_OTHER: other, E2E_NAME: some } = process.env;
const words = 'several words of my own';
const appAddress = 'https://todo.apps.example.com/';

test.use({ viewport: sizes.phone });
// The app, which isn't there.
test.beforeEach(({ context }) => context.route(`${appAddress}**`, (r) => r.fulfill({ contentType: 'text/html', body: '<h1>The app</h1>' })));

async function authenticator(page, context) {
  const cdp = await context.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: {
    protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: false } });
  page.on('dialog', (d) => d.accept('My phone'));
  return {
    touch: (enabled) => cdp.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId, enabled }),
    keys: async () => (await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials.length,
  };
}

// Counts what one has to do. Nobody types a username twice, or sees a password.
async function makes(page, link, name) {
  await page.goto(link);
  await page.getByRole('link', { name: 'I’m new here' }).click();
  await title(page, 'Make your account');
  await page.getByLabel('First name').fill('Robin');
  await page.getByLabel('Last name').fill('Example');
  await page.getByLabel('Email address').fill(`${name}@example.net`);
  await page.getByLabel('Username').fill(name);
  await page.getByRole('button', { name: 'Go on' }).click();
}

async function chooses(page) {
  await title(page, 'Choose a password.');
  await expect(page.getByText('that you will sign in with')).toBeVisible();
  await page.locator('#password-new').fill(words);
  await page.locator('#password-confirm').fill(words);
  await page.getByRole('button', { name: 'Save' }).click();
}

async function signOut(page) {
  await page.goto('/oauth2/logout');
  const sure = page.locator('#kc-logout');
  if (await sure.isVisible()) await sure.click();
  await page.goto('/');
  await title(page, 'Sign in.');
}

async function signIn(page, name) {
  await page.locator('#username').fill(name);
  await page.locator('#password').fill(words);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

test('someone new opens an app, and adds a passkey', async ({ page, context }, info) => {
  test.setTimeout(120_000);
  const { touch, keys } = await authenticator(page, context);
  const name = `${some}-a`;
  await page.goto(app);
  await title(page, 'anna invites you to todo');
  await look(page, info, 'join-1-link');
  await page.getByRole('link', { name: 'I’m new here' }).click();
  await look(page, info, 'join-2-form');
  await page.getByLabel('First name').fill('Jüho');
  await page.getByLabel('Last name').fill('Aalto');
  await page.getByLabel('Email address').fill(`${other}@example.com`);
  await page.getByLabel('Username').fill('Jüho Aalto');
  await page.getByRole('button', { name: 'Go on' }).click();
  await expect(page.getByLabel('Username')).toHaveValue('juho-aalto');
  await expect(page.getByText('This one would do')).toBeVisible();
  await look(page, info, 'join-2-form-name');
  await page.getByLabel('Username').fill(other);
  await page.getByRole('button', { name: 'Go on' }).click();
  await expect(page.getByText('This username is in use')).toBeVisible();
  await page.getByLabel('Username').fill(name);
  await page.getByRole('button', { name: 'Go on' }).click();
  await expect(page.getByText('There is an account with this email address')).toBeVisible();
  await look(page, info, 'join-2-form-address');
  await page.getByLabel('Email address').fill(`${name}@example.net`);
  await page.getByRole('button', { name: 'Go on' }).click();
  await title(page, 'Choose a password.');
  await look(page, info, 'join-3-password');

  // They leave, and open the link again.
  await page.goto(app);
  await look(page, info, 'join-1-link-again');
  await page.getByRole('link', { name: `Go on as ${name}` }).click();
  await chooses(page);

  await title(page, 'You can open todo');
  await expect(page).toHaveURL('/joining/passkey');
  await expect(page.getByRole('heading', { level: 2 })).toHaveText('Next time, sign in with your face, fingerprint or PIN');
  await look(page, info, 'join-4-passkey');
  await page.getByRole('link', { name: 'Add a passkey' }).click();
  await title(page, 'Add a passkey.');
  await look(page, info, 'join-5-passkey-login');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await title(page, 'Nothing was changed.');
  await expect(page.getByRole('link', { name: 'Open todo' })).toHaveAttribute('href', appAddress.slice(0, -1));
  await look(page, info, 'join-6-passkey-cancelled');
  await touch(true);
  await page.getByRole('link', { name: 'Try again' }).click();
  await page.getByRole('button', { name: 'Add it' }).click();
  await title(page, 'Your passkey is ready.');
  expect(await keys()).toBe(1);
  await touch(false);
  await look(page, info, 'join-6-passkey-ready');
  await page.getByRole('link', { name: 'Open todo' }).click();
  await expect(page).toHaveURL(appAddress);

  // Nobody is asked twice.
  const answer = page.waitForResponse((r) => r.url().endsWith('/joining/passkey'));
  await page.goto('/joining/passkey').catch(() => {}); // the app isn't there
  expect((await answer).headers().location).toBe(appAddress.slice(0, -1));

  // Both sign in.
  await signOut(page);
  await touch(true);
  await page.getByRole('link', { name: 'Sign in with Passkey' }).click();
  await expect(page.locator('.account summary')).toBeVisible();
  await touch(false);
  await signOut(page);
  await signIn(page, name);
  await expect(page.locator('.account summary')).toBeVisible();

  // The account is finished, so the link leads into none without its password.
  await signOut(page);
  await page.goto(app);
  await expect(page.getByRole('link', { name: 'I’m new here' })).toBeVisible();
});

test('someone new makes apps, and wants no passkey', async ({ page, context }, info) => {
  await authenticator(page, context);
  await makes(page, many, `${some}-b`);
  await chooses(page);
  await expect(page).toHaveURL('/joining/passkey'); // the page before it has the same title
  await title(page, 'You can publish apps');
  await look(page, info, 'join-4-passkey-creator');
  await page.getByRole('button', { name: 'Not now' }).click();
  await expect(page).toHaveURL('/');
  await title(page, 'Let’s make your first app.');
});

test('a browser that can have no passkey is led on', async ({ page }) => {
  await makes(page, one, `${some}-c`);
  await chooses(page);
  await expect(page).toHaveURL('/');
  await title(page, 'Let’s make your first app.');
});

test('a browser without the script has a way on', async ({ browser }) => {
  const context = await browser.newContext({ javaScriptEnabled: false, baseURL: 'http://localhost:8199' });
  const page = await context.newPage();
  await makes(page, many, `${some}-d`);
  await chooses(page);
  await expect(page).toHaveURL('/joining/passkey');
  await title(page, 'You can publish apps');
  await expect(page.getByRole('button', { name: 'Not now' })).toBeHidden();
  await page.getByRole('link', { name: 'Make your first app' }).click();
  await title(page, 'Let’s make your first app.');
  await context.close();
});

test('the login is signed in as someone else', async ({ page }, info) => {
  await page.goto('/joining');
  await signIn(page, other);
  await title(page, 'That didn’t work'); // no link was opened
  const name = `${some}-e`;
  await makes(page, many, name);
  await title(page, `You are signed in as ${other}`);
  await expect(page.getByText(`no account was made for ${name}`)).toBeVisible();
  await look(page, info, 'join-other');
  // They sign out, and go on as somebody new.
  await page.getByRole('link', { name: 'Sign out' }).click();
  const sure = page.locator('#kc-logout');
  if (await sure.isVisible()) await sure.click();
  await page.goto(many);
  await page.getByRole('link', { name: `Go on as ${name}` }).click();
  await chooses(page);
  await expect(page).toHaveURL('/');
  await title(page, 'Let’s make your first app.');

  // Or they join as who they are.
  await signOut(page);
  await signIn(page, other);
  await makes(page, app, `${some}-f`);
  await title(page, `You are signed in as ${other}`);
  await page.getByRole('button', { name: `Join as ${other}` }).click();
  await expect(page).toHaveURL(appAddress);
});
