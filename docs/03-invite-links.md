# R3 — Creators invite viewers

**Scope**: an app's author makes an invite link. Whoever opens it can open the app, and
someone without an account gets one on the way. No change to the VM or the worker.

**Builds on**: [R1's roles](01-roles.md) and [R2's guests](02-app-access.md). Someone who
joins becomes a viewer and a guest of the app, by the same record and the same copy.

**Chunk prefix**: `IL`.

## Why

The operator makes every account by hand, so sharing an app with someone new waits for
them. The owner asked for it on 2026-12-30: a link that gives whoever opens it access to
the app, and that lets people without an account register.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone without an account gets from the link to the open app, without the operator | IL3, with a person who has never been here |
| Someone who has an account gets there without a second one | IL2 tests |
| Without a working link nobody gets an account, a role or an app | IL2 and IL3 tests |
| A link can't make a creator, and gives no account back what the operator took away from it | IL2 tests |
| When a link has ended, or its author may no longer publish, it lets nobody in | IL2 tests |
| Whoever takes over the program that makes accounts can't touch any account that wasn't made through a link | IL1: tried with its own credential |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | How does someone without an account get one? | **The login's own registration page, open to all.** Only a setting, and an account without an invitation can do nothing here. But strangers could make empty accounts. The alternatives: an extension of our own in the login that checks the link, or a program of ours that makes the accounts | **A program of ours**, 2026-12-30 (D3) |
| OD2 | What can someone open who joined through a link? | **Only that app.** Otherwise a creator's link also lets people into the apps that others have opened to all viewers | **That app and all that are open to all viewers**, 2026-12-30: they become a viewer |
| OD3 | May an agent make links by itself? | **No.** Until now an agent could only let in people who have a role. A link lets in anyone who has it | **Yes**, 2026-12-30 (D8) |
| OD4 | How far does a link reach? | **7 days and 10 people** | **Until it is ended, up to the app's 40 guests**, 2026-12-30 |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **An app has at most one link.** Its author can see it again, end it, or replace it with a new one. | One thing to look at and to end. It is reached from the app's page, like the guests. |
| D2 | **The database holds only a random number for each link, never used twice, and which key it belongs to. The link itself is computed from the number, the app's name and a key in the publisher's settings.** Without a key, nobody can join and no link is shown. | It can be shown again although the database and its backups hold nothing that opens anything. Replacing the key ends all links at once, and taking it away switches joining off. |
| D3 | **Accounts are made by a program of its own, the *registrar*,** in the same image, like the access check. It can do one thing for the publisher: make an account with a new name. *Revised 2026-12-31:* two things. It also lists somebody's own passkeys, for a code that the login gave to that person and without its credential ([docs/18](18-your-account.md#decisions), D10). *Revised 2027-01-02:* three. With another credential, which can only look, it tells about people's accounts ([docs/21](21-people-from-the-login.md#decisions), D2). *Revised 2027-01-02:* where vouching is switched on, it makes no accounts any more. It tells the login who somebody new is, and the login makes them ([docs/24](24-joining-without-a-one-time-password.md)). | It needs a credential for the login, which the publisher must not have. The publisher reads what people upload and answers the internet. |
| D4 | **That credential reaches only accounts that the registrar made.** The login puts them into a group, and the credential has rights over that group's members and nothing else. *Revised 2027-01-02:* accounts that the login makes aren't in that group, so the credential can't reach them. It goes in the end ([docs/24](24-joining-without-a-one-time-password.md#decisions), D13). | [Tried](#the-registrar). With the usual right to manage users, breaking into it would mean taking over everyone. |
| D5 | **The person gets a one-time password on the page, and the login makes them choose their own.** *Revised 2027-01-02:* where vouching is switched on, there is none, and they choose a password at the login at once ([docs/24](24-joining-without-a-one-time-password.md)). | It is how the operator does it by hand. Our pages never see the password that they will use, and no email has to be sent. |
| D6 | **Joining gives the viewer role only to an account that never had its role changed.** One that the operator set to `none` is refused. Creators stay creators. An account that is to stay without a role is set to `none`, not just left alone. | The operator's decision must outlast a link. *This changes [docs/01](01-roles.md#decisions), D8: only the operator makes creators, but a link can now make viewers.* |
| D7 | **Removing any guest ends the app's link**, whoever removes them and by whatever way, and the author is told. Setting someone's role to `none`, by command or on [R4's page](04-new-console.md#the-operators-pages), ends the links of all apps that they are a guest of. | They would come back through it, with a new account if need be. |
| D8 | **Agents get a tool of its own for links**, marked as one that a client should ask about, and are told to use it only if their person asked for a link. | OD3. Apart from `share_app`, so that a person can allow the one without the other. |
| D9 | **Opening the link changes nothing.** Joining takes a button. | Chat programs open links to show a preview. |
| D10 | **The operator hears of everyone new**, with the app and whose link it was. | They no longer make the accounts, so this is how they know who is here. |
| D11 | **Every link that doesn't work gets the same answer**, whether it never existed, has ended or is full. Someone who is refused although the link works is told so. | A name in it isn't confirmed. But a new link doesn't help someone whom the operator refused. |

## Considered and rejected

| Option | Why not |
|---|---|
| Open registration in the login | Was recommended, see OD1. It worked in a trial: after registering one comes back to where one was |
| An extension in the login that checks the link | Java inside the one program that everyone's login depends on, to be tried again with each of its updates |
| The publisher makes the accounts itself | D3 |
| The login's own invitations | They are made for one email address and are sent there. We have no addresses and send no email |
| The person chooses their password on our page | It would pass through us (D5) |
| A role that opens only the app one was invited to | OD2 |
| Links in the database, or their hashes | With the links, a backup lets people in. With hashes, the author can't see their link again |
| The author approves each person | They made the link to avoid that. They see who joined, and can remove them |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. The access check stays as it
is. What is new is that the internet can reach a page that makes accounts.

| Attempt | What stops it | Shown by |
|---|---|---|
| Guess a link | It holds 256 bits that only the key can produce | IL2 test: a link with one character changed, or with another app's name, is refused |
| Make many accounts with a good link | An app takes 40 guests, and the links of one person make at most 40 accounts in 24 hours. The registrar makes at most 100 a day for all, on its own count. The proxy limits each address | IL1 and IL3 tests |
| Join in someone else's name through their browser | The page refuses requests from other origins and can't be framed, as the console | IL2 test |
| Take a name that looks official, or that somebody had | Some names are reserved. The login refuses one that is in use, also by an account that is disabled. So the operator disables accounts and doesn't delete them ([R2](02-app-access.md#decisions), D12) | IL3 tests |
| An app talks its author's agent into making a link | **Only what the agent was told, and whether its client asks the person** (OD3, accepted). The link must then still get out. Whoever has it becomes a viewer, and so can open every app that is open to all viewers. The operator hears of each | IL2: tried with a real agent and a log that asks for it |
| Pass a link on | **Nothing** (OD4, accepted). The author sees who joined, and ends the link | – |
| Take over the publisher | It can have accounts made, and give roles, which it always could. It sees the one-time passwords that it shows, so it can use such an account until its owner has signed in. It can't change an account or see the password that they chose | IL1 |
| Take over the registrar | **The accounts made through links are lost to it**: it can set their passwords. No others are. *Since 2027-01-02* it can also read all accounts, once it has [the credential for that](21-people-from-the-login.md#containment) | IL1 |
| The VM reaches the registrar | The layers that keep it from everything private | IL1, from the VM |

Since a creator can publish code, an account made through a link should leave the group once
its owner becomes one. The operator does that in the login, and `admin role <who> creator`
says so if the account came from a link. *Revised 2026-12-31, as the owner decided:* who joins
through [an operator's link for creators](16-creator-links.md) is one at once, and the operator
takes the account out afterwards.

## Design

### What a person sees

1. **The link**, on the console's domain. It works without a login and says: "*anna* invites
   you to *garden-diary*", what an account here is, and that the operator can see what apps
   store. Two ways on: "I have an account" and "I'm new here".
2. **With an account**: the login, then "Join as *ben*" and a button. Then the app.
3. **New**: one chooses a username. The next page shows it with a one-time password, says to
   copy that, and leads to the app. The app asks for the login, which makes them choose a
   password of their own and asks for an email address and a name, as for everyone. Then
   the app opens.

Sending the form twice, by a second tap or a reload, shows the same page with the same
password for ten minutes. The server gives each form a random value of its own. The one-time password is
computed from that, the username and the key. The join keeps only a hash of the value, by
which the second sending is told from someone else who wants the same name. If someone loses the password after
that, the operator sets a new one.

| Why it doesn't work | What one is told |
|---|---|
| The link never existed, has ended or is full, or its author can't publish | "This link doesn't work any more. Ask the person who sent it for a new one" |
| The operator set this account to `none`, or the audit log and OpenFGA disagree about its role | "This account can't join. Ask the operator". Only after signing in |
| This person's own join isn't finished yet | "Almost there. Try again in a moment" |
| OpenFGA, the registrar or the key is missing, the daily limit is reached, or the person's role changed while they were joining | "Joining isn't possible right now. Try again later" |

Usernames are 3 to 30 of `a-z`, `0-9`, `-` and `_`, starting with a letter, and don't look
like the login's IDs.

### Joining

The record gets, for each app, the link's number and whether it is open, and a table of those
who joined: app, link, user, when, and how far it got.

First, outside any transaction, the publisher asks OpenFGA whether the link's author may
publish and what role the person has. Without an answer it refuses, as everywhere.

| Step | If it fails here |
|---|---|
| 1. In one transaction: is the link open, is there room for one more guest, is the daily limit free? Take a place, for ten minutes at most. For a new account, also write the event that the limit counts, under the author's ID | Nothing has happened |
| 2. Someone new: the registrar makes the account and answers with its ID | If the registrar refused or couldn't be reached, the place is free at once. If the answer was lost or the publisher died, the place runs out and the leader frees it. Then an account without a role may be left, which can do nothing. It is reported |
| 3. In one transaction: **is the same link still open, the place still held, and the person's last change of role the one that the first check saw?** Then the user, the guest, the audit log with the new role, the notification | The same. The person is told what the table above says |
| 4. The viewer role, then the copy of the app's access, as in [R2](02-app-access.md#the-copy) | The leader finishes it within seconds. Until then the app refuses them |
| 5. The page with the password | It can be asked for again, see above |

Step 4 takes the lock for changes of roles and gives the role only if this join is still the
person's last change of role in the audit log. It only adds the viewer relation. The call that
the operator's command uses also removes `creator`, so it isn't used here. So neither a `none`
nor a promotion is undone, whenever it comes. If the role has changed since, step 4 closes the
join without giving one, and the next try goes by the person's role at that time.

*Added 2026-12-30, with IL2 and IL3:*

- For someone who has an account nothing slow stands between steps 1 and 3, so they are one
  transaction.
- The way to the login can't have the link in its address: the login gets that address and
  logs it. So opening the link sets a cookie for the console's host, which `/joining` reads,
  and that page needs the login. Nothing changes here by opening the link, as D9 asks.
- After joining, the page forwards to the app by itself instead of a redirect, which browsers
  refuse for a form that leads to another site.
- If the account was made but step 3 fails, the join is given up and the operator told, with
  the account's ID.
- A form that was sent once can't be sent with another name. After a name that is in use, the
  page has a new form.
- Step 3 also looks whether the link's author was made something other than a creator since the
  first check.
- An author who adds guests by hand can't use up the places that step 1 holds.

The daily limit counts the audit log, like the others, so deleting an app doesn't reset it. It
counts tries, also those that fail. So whoever has the link can use it up for the day. That
stops only new accounts: people who have one can still join, and the page says so.

A link ends when its author ends or replaces it, when a guest is removed (D7), or when the app
is deleted. While its author can't publish it doesn't work. Making the app invite-only or
opening it to all viewers leaves the link alone. Whoever joins an app that is open to all
viewers is a guest all the same, and stays one when it is closed.

**After a restore of the publisher's database**, links that had ended are open again, joins
that had failed look unfinished, and roles that were taken away since are missing from the
audit log. So:

1. The key is taken out of the settings **before the publisher starts**. Nobody can join, and
   the leader finishes no join.
2. The operator goes through the collected logs since the backup, as R2 asks, and sets `none`
   again where it was set.
3. A new key goes in. Links and unfinished joins that belong to the old one are dropped, and
   authors make new links. Joins that had got past step 3 are reported: the operator gives
   those people their role, or sets `none`.

**Before IL2 goes live**, the operator sets `none` for every account that was left without a
role on purpose. R1 kept no record of those, and to D6 they would look new.

### The registrar

`/publisher registrar` listens for the publisher alone, with a key of its own, and takes one
order: a username and a one-time password of at least 20 characters. It makes the account in
the group, enabled, and answers with its ID. It logs the name and never the password. It has no order to change, read, list or delete
accounts. *Since 2026-12-31* a second order [lists somebody's own passkeys](18-your-account.md#the-list), and *since 2027-01-02* a third [tells about people's accounts](21-people-from-the-login.md#design).

*Added 2026-12-30, with IL1:*

- The 100 accounts a day are counted in the memory of one copy. So only one runs, and a
  restart starts the count again. The publisher's own limits are in its database.
- If the login's answer was lost, the registrar says that it doesn't know, and doesn't try
  again. An account may then be left, in rare cases one without a password, which nobody can
  sign in to.

Tried on 2026-12-30 with the version of the login that is in use, and a credential with two
rights over one group (its members, and who is in it):

| With this credential | |
|---|---|
| Make an account in the group | Works |
| Make one outside it, or in another group | Refused |
| Make one with a name that exists | Refused, and the account stays as it is |
| Read, change, disable or reset the password of an account outside the group | Refused |
| Bring such an account into the group | Refused |
| Change settings | Refused |
| Reset, disable or delete an account in the group | **Works**, which the design has to live with |
| Take an account out of the group after making it, to give these rights up | Refused. So the operator does it |

*2026-12-31*: the operator has to take such an account out of the group before it becomes a
creator, or an operator, which [R4](04-new-console.md) made possible since. The commands
`admin role` and `admin operator` say so, and so do R4's pages that ask before such a change.

The first sign-in with a one-time password asked for a new one, then for an email address and
a name, and then went back to where it had started.

### The console, the agent and the operator

- **An app's page**: make a link, see it, end it, replace it. Beside each guest: whether they
  came through a link, and when. R4's console has a place for it.
- **The page with a one-time password** loads no script, as those for secrets. *Added
  2026-12-31:* of the link's pages only `/joining` loads the console's, to show that joining
  takes a moment. It needs the login, and has nothing secret.
- **`invite_link`**, a new tool, makes an app's link or returns the one there is. It says that
  whoever has it can join, how many more can, and that it works until it is ended. It can also
  end it. Removing a person with **`restrict_app`** ends it too (D7), making the app
  invite-only doesn't.
  `list_apps` says whether there is one, without showing it.
- **`admin invites`** lists the open links with their authors and how many joined.
  `admin invite-end <app>` ends one.
- People who joined are viewers like any other, so creators find them in
  [R2's list](02-app-access.md#decisions) (D14).

### What this side expects of the private side

- **The login**: the group, and the registrar's credential as tried above. Registration stays
  off.
- **The registrar**: reachable by the publisher only, and it reaches only the login.
- **The proxy**: the link's pages work without a login, with a tight limit for each address.
  Joining with an account needs the login. Links don't end up in its logs,
  or in the login's.
- **The key** for links, among the publisher's settings, and a way to start the publisher
  without it.
- **An alert** when more accounts are made in a day than a group of friends would need.

## Chunks

Built after R2's OA4.

| Chunk | What | Done when |
|---|---|---|
| **IL1** | The registrar. On the private side: the group, the credential and the network. Nothing uses it yet | Tests against the real login server, in the version in use: an account is made, and signs in with its one-time password, once. **Each row of [the table](#the-registrar) is a test**, so that an update of the login can't widen the credential unnoticed. A wrong key, a bad name, the 101st account in a day and any other order are refused. The password is in no log. In production: the publisher reaches it; the VM, an app and the internet don't |
| **IL2** | Links, for people who have an account: the record, the pages, the console, the tool, the commands | Tests: someone without a role and a viewer join and open the app, and a creator who joins stays one. Someone who was set to `none` is refused. Each of these is refused while the same link worked before: ended, replaced, a guest removed, the app deleted and its name used again, the author no longer a creator, another app's name in it, 40 guests. All these answers are the same. Two people who take the last place at once: one gets it. Loading any page changes nothing, and joining from another origin is refused. A failure after each step is finished by the leader or leaves nothing, and its place is free again. **Between steps 1 and 3**: the link is ended, a guest is removed, the app is deleted and its name used again, the operator sets `none`; nobody joins. Or the operator makes them a creator, and they stay one. **Between 3 and 4**: the operator sets `none`, and it stays; or creator, and it stays; the join is closed, and a creator can join another app. After a restore, without the key nobody joins and the leader finishes nothing; with a new one, no older link works, someone set to `none` again stays out, and a new link works. `admin role … none` ends the links of the apps that the person is a guest of. Forged identity headers count for nothing on the pages without a login. Neither the database nor any log of ours holds a link, also not when a page fails. With a real agent: it makes a link when asked to, and not when an app's log asks. In production: a second account joins and opens the app |
| **IL3** | Accounts for new people | Tests with the registrar: a new person gets an account, the viewer role and the app. Without a working link no account is made, whatever is sent. A name that is in use, belongs to a disabled account, is reserved or looks like an ID is refused, and another one works. The form sent twice makes one account, takes one place and shows the same password, and after ten minutes no password. Someone else who sends the same name gets no password and is told that it is in use. The 41st try in a day is refused, also if several come at once through different apps of one author. With the registrar away, the page says to try later, no place is lost, and people with an account still join. The one-time password is on one page only, which isn't cached. In production: **someone who has never been here gets from the link to the app on their phone**, without help, and the operator is told. README and the operator's steps for inviting are updated |

## Out of scope

- **Links that make creators.** *2026-12-31: an operator can make those since
  [R16](16-creator-links.md). An app's link still never does.*
- **Invitations by email**, and recovering a lost password by oneself. Both need email.
- **Links to something other than an app**, such as a group (R9).
- **Removing accounts that nobody uses.** The operator does it in the login.
