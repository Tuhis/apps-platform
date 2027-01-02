// Someone new, from their one-time password to a passkey and a new password. All
// is real but the authenticator: the console, its proxy, the login and its theme.
import { expect, test } from '@playwright/test';
import { createHash } from 'node:crypto';
import { look, title } from './look.js';

const { E2E_USER: user, E2E_PASSWORD: given } = process.env;
const first = 'several words of my own', second = 'other words, also my own';

async function inConsole(page) {
  await expect(page).toHaveURL('/');
  await expect(page.locator('.account summary')).toBeVisible();
}

async function signIn(page, password) {
  await page.locator('#username').fill(user);
  await page.locator('#password').fill(password);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
}

async function choose(page, a, b = a) {
  await page.locator('#password-new').fill(a);
  await page.locator('#password-confirm').fill(b);
  await page.getByRole('button', { name: 'Save' }).click();
}

async function account(page) {
  await page.goto('/');
  await page.locator('.account summary').click();
  await page.getByRole('link', { name: 'Your account' }).click();
  await title(page, `You sign in as ${user}.`);
}

async function signOut(page) {
  await page.goto('/oauth2/logout');
  const sure = page.locator('#kc-logout');
  if (await sure.isVisible()) await sure.click();
  await page.goto('/');
  await title(page, 'Sign in.');
}

// The console's client in the login gives nothing away: see docs/18-your-account.md, D2 and D3.
async function onlyForThis(page, login, codes) {
  const verifier = 'v'.repeat(43), done = 'http://localhost:8199/account/done';
  const ask = (to) => page.goto(`${login}/auth?${new URLSearchParams({ client_id: 'account-actions', response_type: 'code', scope: 'openid', redirect_uri: to,
    state: 'x', code_challenge: createHash('sha256').update(verifier).digest('base64url'), code_challenge_method: 'S256' })}`);
  const redeem = async (code, more) => (await page.request.post(`${login}/token`, { form: { grant_type: 'authorization_code', client_id: 'account-actions', redirect_uri: done, code, ...more } })).status();

  codes.length = 0;
  await ask(done);
  expect(codes).toHaveLength(1);
  expect(await redeem(codes[0], { code_verifier: verifier }), 'who made the challenge').toBe(200);
  codes.length = 0;
  await page.goto('/account/passkey');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await title(page, 'Nothing was changed.');
  expect(codes).toHaveLength(1);
  expect(await redeem(codes[0], { code_verifier: verifier }), 'the console\'s code').toBe(400);

  codes.length = 0;
  await ask('http://localhost:8199/account');
  await expect(page.getByText('Invalid parameter: redirect_uri')).toBeVisible();
  expect(codes).toHaveLength(0);
}

test('someone new gets a password, a passkey and another password', async ({ page, context }, info) => {
  test.setTimeout(180_000);
  const cdp = await context.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  // Presence is only simulated while a passkey is asked for, as the login also
  // offers them while one types.
  const { authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', { options: {
    protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true, automaticPresenceSimulation: false } });
  const touch = (enabled) => cdp.send('WebAuthn.setAutomaticPresenceSimulation', { authenticatorId, enabled });

  // The console sends whoever isn't signed in to the login.
  await page.goto('/');
  await title(page, 'Sign in.');
  await look(page, info, 'sign-in');
  await signIn(page, 'not the password');
  await expect(page.getByText('don\'t belong together')).toBeVisible();
  await look(page, info, 'sign-in-wrong');
  await signIn(page, given);
  await title(page, 'Choose a password.');
  await expect(page.getByText('that you will sign in with')).toBeVisible();
  await look(page, info, 'first-password');
  await choose(page, 'a'.repeat(13));
  await expect(page.getByText('at least 14 characters. Several')).toBeVisible();
  await choose(page, first, second);
  await expect(page.getByText('aren\'t the same')).toBeVisible();
  await look(page, info, 'first-password-wrong');
  await choose(page, first);
  await title(page, 'Who are you?');
  await look(page, info, 'profile');
  await page.locator('#email').fill(`${user}@example.com`);
  await page.locator('#firstName').fill('Robin');
  await page.locator('#lastName').fill('Example');
  await page.locator('#kc-update-profile-form [type=submit]').click();
  await inConsole(page);

  // The other pages that people here get to see.
  const login = 'http://localhost:8183/realms/test/protocol/openid-connect';
  await page.goto(`${login}/auth?client_id=nobody&response_type=code`);
  await look(page, info, 'error');
  await page.goto(`${login}/auth?client_id=agent&response_type=code&scope=openid&redirect_uri=${encodeURIComponent('http://localhost:8199/account')}`);
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Claude Code');
  await look(page, info, 'consent');
  await page.goto(`${login}/logout`);
  await look(page, info, 'sign-out');

  // Cancelling adds nothing.
  await account(page);
  await page.getByRole('link', { name: 'Add a passkey' }).click();
  await title(page, 'Add a passkey.');
  await look(page, info, 'passkey');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await title(page, 'Nothing was changed.');
  await touch(true);
  expect((await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials).toHaveLength(0);

  page.on('dialog', (d) => d.accept('My phone'));
  await page.getByRole('link', { name: 'Try again' }).click();
  await page.getByRole('button', { name: 'Add it' }).click();
  await title(page, 'Your passkey is ready.');
  expect((await cdp.send('WebAuthn.getCredentials', { authenticatorId })).credentials).toHaveLength(1);
  await touch(false);
  // Loading it again doesn't say it again.
  await page.reload();
  await title(page, `You sign in as ${user}.`);

  const codes = [];
  page.on('request', (r) => { const u = new URL(r.url()); if (u.pathname === '/account/done') codes.push(u.searchParams.get('code')); });

  // It signs in, without the password.
  await signOut(page);
  await touch(true);
  await page.getByRole('link', { name: 'Sign in with Passkey' }).click();
  await inConsole(page);
  await touch(false);

  await onlyForThis(page, login, codes);

  // The Go test has set that a sign-in from an earlier second is too old.
  await account(page);
  await page.waitForTimeout(2000);
  await page.getByRole('link', { name: 'Change password' }).click();
  await expect(page.getByText('Sign in again, so that')).toBeVisible();
  await look(page, info, 'sign-in-again');
  await page.locator('#password').fill(first);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await title(page, 'Choose a password.');
  await expect(page.getByText('that you will sign in with')).toBeHidden();
  await look(page, info, 'password');
  await choose(page, second);
  await title(page, 'Your password is changed.');

  await signOut(page);
  await signIn(page, first);
  await expect(page.getByText('don\'t belong together')).toBeVisible();
  await signIn(page, second);
  await inConsole(page);

  // The list, and removing. With a password, also the only passkey can go.
  const keys = async () => { await account(page); await page.getByRole('link', { name: 'See or remove your passkeys' }).click(); await title(page, 'Your passkeys.'); };
  const rows = page.locator('.keys li');
  await keys();
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText('My phone');
  await expect(page.getByText('also sign in with your password')).toBeVisible();
  // Loading it again asks the login again.
  await page.reload();
  await expect(rows).toHaveCount(1);
  await page.getByRole('link', { name: 'Remove My phone' }).click();
  await title(page, 'Remove this passkey?');
  await expect(page.getByText('“My phone” can\'t sign in')).toBeVisible();
  await look(page, info, 'removal');
  await page.getByRole('button', { name: 'Keep it' }).click();
  await title(page, 'Nothing was changed.');
  await page.getByRole('link', { name: 'Your passkeys' }).click();
  await expect(rows).toHaveCount(1);
  await page.getByRole('link', { name: 'Remove My phone' }).click();
  await page.getByRole('button', { name: 'Remove it' }).click();
  await title(page, 'Your passkey is removed.');
  await page.getByRole('link', { name: 'Your passkeys' }).click();
  await expect(page.getByText('You have none yet')).toBeVisible();

  // The authenticator still has it, and the login takes it no more.
  await signOut(page);
  await touch(true);
  await page.getByRole('link', { name: 'Sign in with Passkey' }).click();
  const unknown = page.getByText('doesn\'t know this passkey');
  await expect(unknown).toBeVisible();
  // This page offers passkeys again by itself, and the authenticator may have
  // answered that already.
  await touch(false);
  await page.waitForTimeout(1000);
  await expect(unknown).toBeVisible();
  await look(page, info, 'removed-passkey');

  // Signed in to the login as somebody else, one gets nobody's list.
  await page.goto('/');
  await signIn(page, second);
  await inConsole(page);
  await context.clearCookies({ domain: 'localhost', path: '/realms/test/' });
  await page.goto('/account/passkeys');
  await title(page, 'Sign in.');
  await page.locator('#username').fill(process.env.E2E_OTHER);
  await page.locator('#password').fill(first);
  await page.getByRole('button', { name: 'Sign in', exact: true }).click();
  await title(page, 'The login has another account.');
  await expect(rows).toHaveCount(0);
});
