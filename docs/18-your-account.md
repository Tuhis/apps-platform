# R18 — Your account

**Scope**: a page in the console from which one adds a passkey or changes one's password. The
login, Keycloak, does both on pages of its own and sends the person back. No change to the VM,
the worker or OpenFGA's model. *Since `YA3`* it also lists one's passkeys, which the registrar
asks the login for.

**Builds on**: [R4's console](04-new-console.md), and what [R3](03-invite-links.md#decisions)
decided about credentials: the publisher has none for the login (D3), and our pages never see
a password that someone uses (D5).

**Chunk prefix**: `YA`.

## Why

Everyone here can have a passkey, but people who joined through a link start with a
password. Both are changed on the login's account page, which nothing in the console leads to.
The owner asked on 2026-12-31 for a way to do it from the console.

## What "done" means

| Goal | Verified by |
|---|---|
| From any page of the console, one gets to adding a passkey or changing the password, and ends up back in the console | `YA1` browser tests against the real login, and once in production on a phone |
| The page one comes back to says what happened: done, cancelled or failed | `YA1` tests |
| Neither the publisher nor the console can change an account, or sees a password or a token | `YA1` tests |
| Nobody can be shown "done" by a link that somebody made | `YA1` tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Is a short trip to the login's pages fine, or must the forms be the console's own? | **The trip.** Forms of our own [need far more, and undo R3's D3 and D5](#considered-and-rejected) | **The trip**, 2026-12-31 (D1) |
| OD2 | Does the page list one's passkeys, with a way to remove each? | **Not now.** It links to the login's account page, which does both. To list them, the publisher would have to hold a token that reads the account | **Not answered on its own.** Built as recommended, after the owner said on 2026-12-31 to build it all. Listing them can still be added. **Then yes**, 2026-12-31, with one's passkeys on a page of the console (`YA3`, D10 to D12) |
| OD3 | Do the login's pages get the console's look (`YA2`)? | **Yes, after `YA1`.** Without it the trip looks like leaving for another site. It is work on the private side, to be checked with each update of the login, and it can be switched on for this trip alone or for all signing in | **Yes, at once and for all signing in**, 2026-12-31 (D9) |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The console sends the person to the login with the one thing to do, `kc_action`, and the login sends them back with how it went.** | It is Keycloak's own way for this. The login keeps its rules: its password policy, asking to sign in again, its record of events. |
| D2 | **The login gets a client for this alone**: public, with PKCE, no scopes, and one exact address to return to. | The console's own client returns to an address that belongs to the proxy, which would take the answer for a sign-in. |
| D3 | **The code that comes back is thrown away.** The publisher makes a PKCE challenge and keeps nothing that answers it. | So no token ever exists, and a code that ends up in a log or the browser's history is worth nothing. |
| D4 | **What came back counts only with the random value that the console set in a cookie before.** Otherwise one just gets the account page. | Else a link could tell someone that their password was changed. |
| D5 | **The client's name is an optional setting.** Without it the page, its addresses and its menu entry aren't there. | A release must work before the login has the client. It also is the way to switch this off. |
| D6 | **The page is for everyone who can open the console**, viewers too. | They sign in the same way. |
| D7 | **It says that "Sign out from other devices" also signs out one's agents.** Viewers, who have none, aren't told. | [Tried](#what-was-tried): it does, and the login's page doesn't say so. |
| D8 | **It doesn't say whether one has a passkey or a password.** | It would need the token of OD2. So the words fit both: someone with only a passkey is told that this adds a password. *Since `YA3`* the list says it, and this page still doesn't: it opens without asking the login. |
| D9 | **The login's pages get the console's look everywhere, with a stylesheet and texts of ours on top of Keycloak's own theme.** Its source and tests are here, in `login-theme/`, and the private side has a copy. | OD3. A login that always looks the same makes a false one easier to notice. Templates of our own could break signing in with an update of Keycloak. Here the pages are tested with the version in use. |

| D10 | **The registrar asks the login for the list, and the publisher gets only the list.** The login gives the browser a code for a client of its own, the publisher hands that on with the answer to its challenge, and the registrar turns it into a token, uses it once and forgets it. | *Added 2026-12-31, with `YA3`.* The publisher can't reach the login and should stay so: it handles friends' files. The registrar can already. It doesn't use its own credential for this, so the list is always that of whoever is signed in at the login. |
| D11 | **The token can look, and not change anything**: the one role `view-profile` of Keycloak's own account API, for a minute, with nothing to renew it. | It can also read one's name, email and sign-ins. Keycloak has no role for the passkeys alone. |
| D12 | **Removing is one more thing to do at the login, `delete_credential`.** It shows the passkey's name, asks, and sends the person back. The console offers it for all but someone's only way to sign in. | As D1. The publisher still can't remove one. What the console offers is no protection: whoever opens the address themselves can remove their last one, as on the login's own page. |

## Considered and rejected

| Option | Why not |
|---|---|
| Our own form for the password | Keycloak's API for one's own account can't change a password. So the publisher would need rights over everyone's account, and would see the passwords |
| Our own page that makes the passkey | A passkey belongs to the login's domain, and only the login's own page can store one. It would need an extension in the login, which R3 rejected for links, and a passkey for the console's domain too |
| The login's pages in a frame | It refuses to be framed, and should |
| Only a link to the login's account page | Little work, but one has to find the way there and back oneself, through a page with much else on it |
| Listing with the registrar's own credential | It could then read anyone's, and would have to believe the publisher whose list is asked for. It also reaches only accounts made through a link |
| Asking the login from a script in the browser | The token would be where a script could take it, and the page would need one to show anything |
| The login's own account page in the console's look | It is an app of its own that changes with updates, has much else on it, and no way back |
| Giving the console's own client a second address to return to | It has a secret and scopes, and its codes are worth a session (D2) |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case.

| Attempt | What stops it | Shown by |
|---|---|---|
| An app or a site sends someone to these addresses | Opening them changes nothing. The login's page needs that person to type a password or confirm on their device, and it asks them to sign in again after 5 minutes | `YA1` test: whoever gets to the login's page and leaves it has changed nothing |
| A link that says "Your password is changed" | D4 | `YA1` test: without the cookie, with another value and a second time |
| Send people on to another site through the way back | The login returns only to the client's one address, and the console's page leads only to fixed addresses | `YA1` test: another address is refused by the login |
| Use a code from a log | D3 | `YA1` test: the login refuses it without the answer to the challenge |
| See somebody else's passkeys | The code belongs to who signed in at the login, and the publisher shows a list only to the person it is of | `YA3` tests: somebody else's list is not shown |
| Get someone to redeem a code from a link | D4, with a cookie of its own. The registrar isn't even asked | `YA3` test: without the cookie, or with another value |
| Use the list's code from a log | It works once, for a minute, and only with the answer to its challenge, which is in that person's cookie | `YA3` test: without the answer, and a second time |
| Use the token | It never leaves the registrar, and can't change anything | `YA3` test: with the same token the list is given, and removing, renaming and changing the profile are refused |
| Take over the publisher | It gets no new right over accounts. Since `YA3` it sees the names and dates of the passkeys of who opens the list. It could send people to a false login, as it always could. A passkey can't be used there | – |

## Design

These are the mockups that the owner said yes to, made with the console's stylesheet before anything was built.
The login's pages in the first picture show how it looked until then.

![Adding a passkey on a phone, from the menu to the login and back](18-your-account/flow.png)

![The account page on a computer and a phone, and what one can come back to](18-your-account/account.png)

**"Your account"** is in the menu behind one's initial, above "Sign out". It gets no place in the
main menu: one needs it a few times a year.

| Address | Does |
|---|---|
| `GET /account` | The page |
| `GET /account/passkey`, `GET /account/password` | Sets the cookie and sends the person to the login with `webauthn-register-passwordless` or `UPDATE_PASSWORD`, and their username as a hint |
| `GET /account/done` | Where the login returns to. Compares and removes the cookie, and shows how it went |

The cookie holds a random value and which of the two it was. It is for the console's host only,
can't be read by scripts, is `Secure` and `SameSite=Lax`, and lasts an hour.

| The login says | One sees |
|---|---|
| `success` | "Your passkey is ready." or "Your password is changed." |
| `cancelled` | "Nothing was changed.", with "Try again" |
| Anything else, or an error | "That didn't work.", with "Try again" |
| Nothing that fits the cookie, as when loading the page again | The account page |

The page tells what the login answered, not for whom: at the login one can switch to another account,
and what one does there is done to that one. So the pages one comes back to name no account.

"See or remove your passkeys" leads to the list, or without its setting to the login's account page,
which doesn't send people back.

### The list

*Added 2026-12-31, with `YA3`.*

![The list, the only passkey of someone without a password, the login's question, and its end](18-your-account/passkeys.png)

| Address | Does |
|---|---|
| `GET /account/passkeys` | Sets a cookie with a random value and the answer to the challenge, and sends the person to the login. Who is signed in there comes back at once |
| `GET /account/passkeys/list` | Where the login returns to. Has the registrar get the list, and shows it. Loaded again, it starts over |
| `GET /account/passkeys/remove?id=` | Sends the person to the login with `delete_credential`. They come back to `/account/done` |

The registrar takes `POST /keys`, with the publisher's key as for its other order: a code and the answer
to its challenge. It answers with whose list it is, whether they have a password, and the ID, name and
date of each passkey.

If the login gives no list, the page says so and leads to the login's own. If the login is signed in to
another account than the console, it says that, and shows nothing of the other.

### The login's look

This is `YA2`. Above as proposed, below as it was before:

![The login's pages in the console's look, and as they are today](18-your-account/login-look.png)

It is a theme in the login: a stylesheet and changed texts on top of Keycloak's own, and no templates of our
own, which each update could break. So details may differ from the picture, such as the order of
passkey and password. The files are part of the login's deployment, and a setting of the realm
chooses the theme. The checkbox names the agents itself.

*Added 2026-12-31, with YA2:* this is how it became, in the pictures of the tests:

![The login's pages in the console's look, as built](18-your-account/login-built.png)

- A password comes before the passkey, and the page for signing in again has the same title as the
  first one: both are Keycloak's templates.
- "At least 14 characters" is a text in the theme, as Keycloak says so only after a mistake. It has to
  change with the login's rule. A test checks that 13 are refused.
- Keycloak's page for signing in again has a name field without a label that a screen reader finds.
  Only a template could fix that.

### What was tried

On 2026-12-31, with the version of the login that is in use, a client as in D2, and a browser with a
simulated authenticator:

| | |
|---|---|
| Change the password, add a passkey | Works, and returns `success` |
| Cancel | Returns `cancelled` |
| List with a token that has only `view-profile`, and remove with it | The list comes, removing is refused with 403 |
| Ask for the list at another address than the token was made for | Refused, unless the login has a fixed name of its own, as in production. Tried with both |
| Redeem the code without the answer to its challenge | Refused |
| Start with a sign-in that is too old | The login asks to sign in again. A passkey is enough |
| "Sign out from other devices" | Not ticked by default. Ticked, it ends an agent's session, and this browser stays signed in |

### What this side expects of the private side

- **The login**: the client of D2. Passkeys are already switched on.
- **The proxy**: `/account` and what is below it need the login, as the console's other pages do.
- **The publisher's settings**: the client's name (D5).
- **For `YA3`**: a second client, as `README.md` describes it, and its name in the settings of the
  publisher and the registrar. No new way through the network.
- **For `YA2`**: a copy of `login-theme/`, the setting that chooses it, and a look at it with each update
  of the login.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **YA1** | The page, the way there and back, and the setting | Tests against the real login, in the version in use: a passkey is added with a simulated authenticator and signs in. A password is changed, and the old one no longer works. Cancelling either changes nothing and says so. Each row of [Containment](#containment) that names a test has one, paired with the same request working as it should. Without the setting, the addresses don't exist and the menu is as before. A viewer gets the page without the words about agents, and someone without a role gets what they get everywhere. The code is in no log of the publisher's (*revised 2026-12-31*: [the proxy's has it](#in-production)). The pages are in the gallery and pass the console's browser tests, also with an awful name. In production: the owner adds a passkey on a phone and signs in with it, and changes a password with a test account. `README.md` names the setting and the client |
| **YA2** | The login's look | Signing in, signing in again, the first password, a new password and a new passkey are looked at on a phone and a computer, in light and dark, and with a wrong password. Password managers still fill in the form. With the theme taken away, signing in works as today |
| **YA3** | The list, and removing | Tests against the real login: the list shows a passkey that was added with a simulated authenticator, with its name. Cancelling the removal leaves it, confirming removes it, and it doesn't sign in any more. Each row of Containment that names `YA3` has its test. Someone's only way to sign in isn't offered for removal. Without the settings, all is as before. The code, its answer and the token are in no log of the publisher's or the registrar's. The pages are in the gallery, also with awful names. In production the same with a temporary account |

## In production

Checked on 2026-12-31 with release 1.1.0, a temporary account with the viewer role and a browser with a
simulated authenticator. The account is deleted again.

- From a one-time password to one's own, to the console and to its account page.
- Cancelling the passkey changed nothing and said so. Then one was added, and signed in.
- The password was changed. The old one was refused and the new one signed in.
- The login refuses another address to return to, and a request without PKCE.
- The code is not in the publisher's logs. The proxy's access log has it, as part of the address. It is
  worth nothing there: nobody has the answer to its challenge (D3).

The owner then tried it too, and it works.

`YA3` was checked the same day with release 1.3.0, in the same way: the list shows the new passkey with its
name, also when loaded again. "Keep it" leaves it, "Remove it" removes it, and the login then refuses it.
Neither the publisher's nor the registrar's log has a code or a token.

## Out of scope

- **Renaming a passkey.** Remove it and add it again.
- **Changing one's name, email or username.**
- **Getting back in after losing everything.** The login sends no email. The operator sets a new
  password, as today.
- **Asking people to add a passkey**, such as after joining through a link. *Revised 2027-01-02:*
  [R24](24-joining-without-a-one-time-password.md#passkeys) does.
