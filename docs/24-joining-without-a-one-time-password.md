# R24 — Joining without a one-time password

**Scope**: someone new fills in one page, chooses a password at the login, and is in. They are then
asked to add a passkey as well. It holds for all links: an app's, an operator's and a creator's. No
change to the VM, the worker or OpenFGA's model. The private side has to change.

**Builds on**: [R3's links and registrar](03-invite-links.md), which [R16](16-creator-links.md) and
[R19](19-creators-invites.md) use too, and [R18's way to the login and back](18-your-account.md).
It replaces R3's D3, D4 and D5 once it is built.

**Chunk prefix**: `VF`.

## Why

The owner watched somebody join, and it was painful. They got stuck at the one-time password. On
2027-01-02 the whole way was walked in a browser the size of a phone, with the real login:

- It takes six pages and eight fields, and the username is typed twice.
- The one-time password has 24 characters, to be carried by hand from one page to another. Its
  button is for going on, and leads away from it. Whoever loses it needs the operator.
- "Who are you?" opens with "Please specify this field." in red, three times.
- An email address that is in use is refused on that last page, when the account is already made.
- "Jüho Aalto" is answered with the rule for usernames, and no name that would do.
- Nobody is told that they can have a passkey.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone new gets from the link to the open app by filling in one page and choosing a password | `VF3`, with someone who has never been here, on their phone |
| No page shows a password, and nobody types a username twice | `VF2` browser test, with the real login |
| Vouching makes accounts and never opens a finished one | `VF1` tests, with the real login, in the version in use |
| Whoever leaves before choosing a password can go on for 10 minutes | `VF2` tests |
| Everyone who joins is asked once to add a passkey, and can say no | `VF3` tests |
| No program of ours can change an account any more | `VF4` tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | What replaces the one-time password? | **Vouching**: the login takes our word for who somebody new is, and lets them choose a password | **Vouching**, 2027-01-02, and only for making an account, never for getting into one that exists (D1, D3) |
| OD2 | What if somebody leaves before they have chosen a password? | **They can go on for 10 minutes, in the same browser.** Strictly once would cost them their username and email address, or need the operator | **As recommended**, 2027-01-02 (D4) |
| OD3 | Do we ask people to add a passkey? | – | **Yes, in addition to the password**, 2027-01-02 (D8) |
| OD4 | How strongly? | **A page of its own after joining, where the passkey is the big button and "Not now" the small one.** Making it a must would lock out whoever has a browser that can't, such as some that are built into chat programs | **As recommended**, 2027-01-02 (D8) |
| OD5 | Are people who are here already asked, too? | **Yes, with one row on the Apps page** that goes away for good with "Not now" or once they have one. Viewers who never open the console don't see it | **As recommended**, 2027-01-02 |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The login gets an identity provider of ours**, which says who somebody new is. Keycloak calls this brokering, and has all of it built in. | OD1. It works like "Sign in with Google". There is no code of ours in the login, which R3 rejected. |
| D2 | **The registrar vouches, not the publisher.** The publisher orders a vouch. The registrar checks the name, counts it, gives it a new random identity that is never used for anyone else, and signs it. | The publisher reads what people upload and answers the internet. Broken into, it can have accounts made, as today, but can't name one that exists. |
| D3 | **The login has two locks of its own.** The first time, it only makes an account: if the username or the email address is in use, it refuses and links nothing. Each time, whoever has a password or a passkey must also use it. And nobody can link this provider to the account they have. | OD1. They hold also if the registrar is broken into and vouches for an identity again. [Tried](#what-was-tried). |
| D4 | **The registrar vouches again for the same identity for 10 minutes** after the form was sent, for the browser that sent it. | OD2. Until they have chosen a password there is nothing in the account. Afterwards D3 asks for that password. |
| D5 | **One page asks for username, email address, first and last name.** | The login wants all of them, and then has nothing left to ask but the password. |
| D6 | **The registrar looks first whether the name or address is in use**, with the credential that can only look ([docs/21](21-people-from-the-login.md)), and the page says which. Each try counts for the daily limits. The login still decides. | Otherwise one hears of it on the login's error page. Whoever has a working link could learn that an address has an account here, as they can today at "Who are you?". |
| D7 | **A name that can't be had comes back with one that can**, such as `juho-aalto` for "Jüho Aalto", and a reserved one with why. | The field is then right already, without a script. |
| D8 | **After joining, one page asks for a passkey**: "Next time, sign in with your face, fingerprint or PIN", and that the password still works. Adding it or "Not now" leads on to the app, or to the guide for creators. Without a browser that can, the page isn't shown. | OD3. They have signed in just now, so the login asks for nothing else. Nobody is asked before they are in: a passkey is no reason to give up. |
| D9 | **Joining ends the same way for everybody.** Someone new comes back signed in, and then joins like one who had an account, with the same checks, in the place that was held for them. | One way to become a guest and get the role. Someone whom the operator set to `none` is refused as before. |
| D10 | **If the login was signed in as someone else, we say so**: "You are signed in as *ben*", with "Join as ben" and "Sign out". To go on as *robin* they then open the link again, as the page says. Nothing is joined until they choose. *Revised 2027-01-02:* it was to be "Sign out and go on as *robin*", but the proxy's sign-out always ends at the console. | The login goes on as *ben* without a word. Tried. |
| D11 | **Email addresses aren't written down on the way.** The registrar forgets them after 10 minutes, and no log has them. | The publisher gets those of people with a role from the login anyway. |
| D12 | **The new way is switched on by a setting**, and without it all is as today. `VF4` takes the old one away. | A release must work before the login is ready, and there is a way back. |
| D13 | **In the end, the registrar loses the credential that makes accounts.** The login makes them. | It is what could reset the password of everybody who joined through a link. Taking such accounts out of their group is no longer needed either. |

## Considered and rejected

| Option | Why not |
|---|---|
| Only a better page for the one-time password: a copy button, the username filled in | It softens what people get stuck at, and doesn't remove it |
| The person chooses the password on our page | It would pass through the publisher (R3's D5) |
| Open registration in the login | R3's OD1: strangers could make accounts |
| The publisher vouches itself | D2 |
| A vouch lets in whoever has joined before | OD1. Whoever takes over the registrar would be everybody |
| A lock that always refuses whoever has a password | Two forms of it were tried. One refused everybody, and the other nobody |
| Taking the link between identity and account away after the first time | The registrar would need a right over accounts for it, and it holds only as long as the registrar does |
| A passkey in place of a password | OD3. Whoever loses the device would need the operator |
| Asking for the passkey at the login, right after the password | It comes before they have seen the app, and can't be told from a duty |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case.

| Attempt | What stops it | Shown by |
|---|---|---|
| Get an account without a working link | A vouch is ordered only for a place that is held, as in R3 | `VF2` test |
| Get into an existing account with its username or address | The login only makes accounts (D3) | `VF1` test, also in capitals |
| Use a vouch again, for an account that is finished | The login asks for its password or passkey (D3) | `VF1` tests, for each. **Paired with the same vouch getting in when the lock is taken away** |
| Get someone who is signed in to link the provider to their account | It is switched off. Were it on, the lock above would hold | `VF1` tests, for each |
| Get into an account that is disabled | The login refuses | `VF1` test |
| Take a code from a log or the browser's history | It works once, for a minute, and only for the login, with its secret | `VF1` test: redeemed twice, late, and without the secret |
| Have somebody finish what another browser began | The form's random value is in a cookie for the console's host only, and the login compares its own | `VF2` test: without the cookie, and with another |
| Send somebody on to another site through the way back | The publisher sends people only to the login's one address in its settings, and the login only to ours | `VF2` test |
| Make many accounts, or one with an official name | The limits and the reserved names of R3 | `VF1` and `VF2` tests |
| Take over the publisher | It can have accounts made and give roles, as it always could. In the 10 minutes before someone has chosen a password it could do so in their place, as today with the one-time password. It gets into no finished account | `VF1` test: no order makes the registrar vouch for an identity of the publisher's choice, or after 10 minutes |
| Take over the registrar | It can make accounts under any name that is free, without a limit. It gets into no account with a password or passkey, and from `VF4` can change none. Today it can, if they came through a link | `VF1` tests of the login's locks, `VF4` test |
| The VM reaches the registrar's new address | The layers that keep it from everything private | `VF3`, from the VM |

## Design

### What a person sees

| Page | Whose | |
|---|---|---|
| The link | Ours | As today |
| "Make your account" | Ours | Username, email address, first and last name. It says who will see them, and that they choose a password next |
| "Choose a password" | The login's | Twice, at least 14 characters |
| "You can open *garden-diary*" | Ours | They have joined. It asks for the passkey (D8), or leads on |
| The app, or the guide | | Without signing in again |

*Added 2027-01-02:* **one browser holds one place per link.** Who goes back and mends something, or takes "Begin
anew" or "I have an account" after all, gives up the place from before. Otherwise a link for one person would be
closed to them for 10 minutes by their own typing error. If the login had made the account already, the operator
hears of it. Only the address can't be mended then: the page offers to go on with the username that is made.

Opening the link again within 10 minutes, in the same browser, offers "Go on as *robin*". Later,
or after the registrar was started anew, the username and the address are taken if the account was
made. The page says so, and that the operator can help.

### The way there and back

1. The form is sent. The publisher takes a place as in [R3](03-invite-links.md#joining), and orders a
   vouch. The registrar answers with a ticket, or with what is wrong. The publisher keeps a hash of
   the form's value, as now, and the browser the value in a cookie.
2. The next page forwards to the login, naming our provider. It isn't a redirect, which browsers
   refuse for a form that leads to another site. It uses a client for this alone, as in
   [R18's D2 and D3](18-your-account.md#decisions): public, with PKCE, no scopes, one address to
   return to, and its code is thrown away.
3. The login sends the browser to `/join/vouch` at the publisher. By the cookie this finds the ticket,
   has the registrar make a code for it and for the login's random value, and sends the browser back to the
   login with it.
4. The login redeems the code at the registrar, makes the account and asks for a password.
5. It returns to `/joining/new`, which needs the login, like `/joining`. There the publisher sees who
   they are. If it is the name of the form, they join (D9), and otherwise D10 asks.

Loading `/joining/new` changes something although it is a GET, unlike [R3's D9](03-invite-links.md#decisions):
only with the cookie that sending the form has set, and only once. If the place has run out meanwhile, they take
another, if the link still works.

If nobody comes back within 10 minutes, the place is free again. The registrar tells whether the code was redeemed:
if so, an account without a password and a role may be left, and the operator is told, as today.

### The registrar

| Order, from the publisher | Answers |
|---|---|
| Vouch for a username, an address and a name | A ticket, or `name in use`, `address in use`, `refused`, `failed` |
| A code for a ticket and the login's random value | A code, for 10 minutes after the ticket was made |
| Was a ticket's code redeemed? | Yes or no |

The login reaches it at **another port**, which has only two things: redeeming a code, and the public key. So the
login can't give orders, and the publisher can't redeem. Tickets are in memory only, and one copy runs, as now.

**The key it signs with is in a file** and stays the same after a restart. The login remembers the public one:
in the trial it refused everybody for a while after the key had changed. Replacing it on purpose takes both in
the list of public keys for an hour: the file can have several keys, and the first one signs.

*Found while building, 2027-01-02:* the login keeps its connections to us. After a restart of ours it sent the next code
into a dead one, and refused whoever came with it. So each answer at this port ends its connection.

### The login's settings

These are the whole of D3, and as tried. They go into the tests' realm, and the private side has the same.

| Setting | Is |
|---|---|
| The provider | OpenID Connect, signatures checked, addresses not trusted as checked, not shown on the sign-in page, details taken over only the first time |
| First time | One step: "Create User If Unique", with "Require Password Update". **No step that finds or links an account** |
| Each time after it | For a password, then for a passkey: if the account has one, ask for it. Then an explicit "Allow access" |
| The action `idp_link` | Switched off |

The explicit "Allow access" matters: without it Keycloak refuses whoever has neither. And its "Deny access" can't
take the place of asking: next to it, the condition was never true, and everybody got in.

### The login's words

"The password that you were given works only once" is wrong for someone who was given none. It becomes "Choose the
password that you will sign in with", which also fits when the operator set one. The errors for a name or address in use
get our words, for the rare case that D6 misses. "Sign out from other devices" stays on that page: only a template
could take it away.

### Passkeys

The page after joining uses [R18's](18-your-account.md#design) `/account/passkey`, which then leads on to where the
person was going instead of to the account page. The address is one of ours or the app's that they joined, and is kept
in the cookie, never in the link. The console's script, which `/joining` loads already, finds out whether the browser can
have a passkey. If it can't, the page leads on. Without the script it has
only the button that does. Going to the login from there counts as an answer, also if one cancels: that page has "Try again",
and nobody is asked twice.

For OD5 the publisher keeps one more thing for each person: that they needn't be asked. It is set by "Not now", by adding
a passkey from the console, and when their list of passkeys isn't empty. Whoever added one at the login itself may so be
asked once without need.

### What was tried

On 2027-01-02, with the version of the login that is in use, the settings above and a stand-in for the registrar:

| | |
|---|---|
| Someone new | Chooses a password, and is signed in, also at another app. Nothing else is asked. They sign in with the password later |
| A new identity with the username or address of an existing account, also in capitals | Refused. The account has no link to it |
| The same identity again, for a finished account | Asked for the password. A wrong one is refused. With only a passkey, asked for that |
| The same without the second lock | **Signed in** |
| Someone signed in is sent to link the provider | The login asks, and links it if they go on. The second lock then still holds. With `idp_link` off: nothing is linked |
| Left before choosing a password | Not signed in anywhere. The same identity again gets to the same page |
| A disabled account | Refused |
| Signed in as someone else | Goes on as that person, and makes no account |
| A passkey in the same trip | Works, with a simulated authenticator. Cancelling wasn't tried here |

**Not tried**: the publisher's and the registrar's part, which isn't built, looking first whether an address is
in use (D6), a real phone, and browsers that are built into chat programs.

### What this side expects of the private side

- **The login**: the provider and [its settings](#the-logins-settings), the client for the way there and back, and
  the changed theme.
- **The network**: the login reaches the registrar's new port, and nothing else does.
- **Secrets**: the key for signing, for the registrar only, and the secret that the login shows when it redeems a code.
- **The proxy**: `/join/vouch` works without a login, as all below `/join/`. `/joining/new` needs it. Neither's query gets
  into a log.
- **The publisher's and the registrar's settings**, and last, taking away the credential (`VF4`).

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **VF1** | The registrar vouches, and the login's settings in the tests' realm. Nothing uses it yet | Tests against the real login, in the version in use: each row of [What was tried](#what-was-tried) but the last two, with the real registrar, so that an update of the login can't open a lock unnoticed. Each row of Containment that names `VF1`. A reserved name, a name or an address in use and the 101st in a day are refused, each with its own answer. After a restart, somebody new still gets in. The port for the login takes no order, and the other redeems nothing. No log has an address, a ticket or a code |
| **VF2** | The form, the way there and back, and the login's words, behind the setting | Browser test with the real login: from an app's, an operator's and a creator's link to the app or the guide, with no password shown and nothing typed twice. Leaving at the password page and opening the link again goes on, and after 10 minutes doesn't. Signed in as someone else, nothing is joined until they choose, and both choices work. The form sent twice makes one account and takes one place. A bad name comes back with a good one. Each row of Containment that names `VF2`. R3's tests for what happens between its steps pass for the new way too: the link ended, its maker no longer a creator, the operator sets `none`. With the registrar away, the page says to try later, and people with an account still join. Without the setting, all is as before. The pages are in the gallery, also with awful names, and pass the browser tests. The owner has looked at them |
| **VF3** | Asking for a passkey, after OD4 and OD5, and switching it all on | Browser test: after joining, a passkey is added and signs in, and so does the password. "Not now", cancelling, and a browser that can't have one all lead to the app. Nobody is asked twice. An address to go on to that isn't ours or the app's is ignored. In production: a test account goes the whole way, and the VM doesn't reach the new port. Then **someone who has never been here joins on their phone, from a link in a chat, without help**. README is updated, R3's D3 to D5 are revised, and so is R18's "Out of scope" |
| **VF4** | The old way goes, two weeks after `VF3` without trouble | No page, order or setting for one-time passwords is left. On the private side the credential that makes accounts is taken away. Test: with everything that the registrar has, making, changing, disabling and deleting an account and setting a password are refused, for accounts that came through a link too. The notes about taking accounts out of the group are gone from the commands, the pages and README |

*Checked in production, 2027-01-02, with a test account:* from an app's link to the app with a password chosen and a passkey
added, and both signed in afterwards. Leaving at the password page and opening the link again went on. The same
username and the same address were refused to another browser. The login reaches the registrar's new port. The VM's
side and another program beside it were refused there, while the login got an answer. The proxy's logs had no address
of these pages, and no log that was looked at had an email address or a code. The account and the app are deleted.
**Not checked**: a real phone, and somebody who has never been here.

## Out of scope

- **Getting back in after losing everything.** The login sends no email. The operator sets a new password, as today.
- **Checking the email address**, for the same reason.
- **Clearing away accounts that nobody finished.** The operator hears of each and deletes it in the login.
- **Making passkeys a must**, or taking the password away from who has one.
