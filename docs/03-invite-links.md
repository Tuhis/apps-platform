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
| A link can't make a creator, and gives nothing back that the operator took away | IL2 tests |
| When a link has ended, or its author may no longer publish, it lets nobody in | IL2 tests |
| Whoever takes over the program that makes accounts can't touch the accounts of the operator, the creators or anyone whom the operator invited | IL1: tried with its own credential |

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
| D2 | **The database holds only a number for each link. The link itself is computed from it, the app's name and a key in the publisher's settings.** | It can be shown again although the database and its backups hold nothing that opens anything. Replacing the key ends all links at once. |
| D3 | **Accounts are made by a program of its own, the *registrar*,** in the same image, like the access check. It can do one thing for the publisher: make an account with a new name. | It needs a credential for the login, which the publisher must not have. The publisher reads what people upload and answers the internet. |
| D4 | **That credential reaches only accounts that the registrar made.** The login puts them into a group, and the credential has rights over that group's members and nothing else. | [Tried](#the-registrar). With the usual right to manage users, breaking into it would mean taking over everyone. |
| D5 | **The person gets a one-time password on the page, and the login makes them choose their own.** | It is how the operator does it by hand. Our pages never see the password that they will use, and no email has to be sent. |
| D6 | **Joining gives the viewer role only to someone who never had a role.** Someone whom the operator set to `none` is refused. Creators stay creators. | The operator's decision must outlast a link. *This changes [docs/01](01-roles.md#decisions), D8: only the operator makes creators, but a link can now make viewers.* |
| D7 | **Removing any guest ends the link**, and the author is told. | They would come back through it, with a new account if need be. |
| D8 | **Agents get a tool of its own for links**, marked as one that a client should ask about, and are told to use it only if their person asked for a link. | OD3. Apart from `share_app`, so that a person can allow the one without the other. |
| D9 | **Opening the link changes nothing.** Joining takes a button. | Chat programs open links to show a preview. |
| D10 | **The operator hears of everyone new**, with the app and whose link it was. | They no longer make the accounts, so this is how they know who is here. |
| D11 | **Every link that doesn't work gets the same answer**, whether it never existed, has ended or is full. | A name in it isn't confirmed. |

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
| Make many accounts with a good link | An app takes 40 guests, and the links of one person make at most 40 accounts in 24 hours. The proxy limits each address | IL3 tests |
| Join in someone else's name through their browser | The page refuses requests from other origins and can't be framed, as the console | IL2 test |
| Take a name that looks official, or that somebody had | Some names are reserved. The login refuses one that is in use, and the publisher one that its record has ever seen ([R2](02-app-access.md#decisions), D12) | IL3 tests |
| An app talks its author's agent into making a link | **Only what the agent was told, and whether its client asks the person** (OD3, accepted). The link must then still get out. Whoever has it becomes a viewer, and so can open every app that is open to all viewers. The operator hears of each | IL2: tried with a real agent and a log that asks for it |
| Pass a link on | **Nothing** (OD4, accepted). The author sees who joined, and ends the link | – |
| Take over the publisher | It can have accounts made, and give roles, which it always could. It can't change an account or read a password | IL1 |
| Take over the registrar | **The accounts made through links are lost to it**: it can set their passwords. No others are | IL1 |
| The VM reaches the registrar | The layers that keep it from everything private | IL1, from the VM |

Since a creator can publish code, an account made through a link should leave the group once
its owner becomes one. The operator does that in the login, and `admin role <who> creator`
says so if the account came from a link.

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

If the link doesn't work: "This link doesn't work any more. Ask the person who sent it for a
new one." If a new person loses the one-time password, the operator sets a new one. The
account stays, and trying again takes another name.

Usernames are 3 to 30 of `a-z`, `0-9`, `-` and `_`, starting with a letter, and don't look
like the login's IDs.

### Joining

The record gets, for each app, the link's number and whether it is open, and a table of those
who joined: app, link, user, when, and how far it got.

| Step | If it fails here |
|---|---|
| 1. In one transaction: is the link open, may its author still publish, is there room for one more guest, is the daily limit free? Take the place | Nothing has happened |
| 2. Someone new: the registrar makes the account and answers with its ID and the one-time password | The place is freed. If the answer was lost, an account without a role is left, which can do nothing. It is reported |
| 3. In one transaction: the user, the guest, the audit log, the notification | The same |
| 4. The viewer role, then the copy of the app's access, as in [R2](02-app-access.md#the-copy) | The leader finishes it within seconds. Until then the app refuses them |
| 5. The page with the password | – |

For the author's right to publish and the person's last role, the publisher asks OpenFGA and
the audit log. Without an answer it refuses, as everywhere.

A link ends when its author ends or replaces it, removes a guest, or deletes the app. While
its author can't publish it doesn't work. Making the app invite-only or opening it to all
viewers leaves the link alone. Whoever joins an app that is open to all viewers is a guest
all the same, and stays one when it is closed.

**After a restore of the publisher's database**, a link that has been ended since the backup
is open again. The operator runs `admin invite-end-all` before anything else.

### The registrar

`/publisher registrar` listens for the publisher alone, with a key of its own, and takes one
order: a username. It makes the account in the group, enabled, with a one-time password of at
least 20 random characters, and answers with the ID and the password. It logs the name and
never the password. It has no order to change, read, list or delete.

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

The first sign-in with a one-time password asked for a new one, then for an email address and
a name, and then went back to where it had started.

### The console, the agent and the operator

- **An app's page**: make a link, see it, end it, replace it. Beside each guest: whether they
  came through a link, and when. R4's console has a place for it.
- **The page with a one-time password** loads no script, as those for secrets.
- **`invite_link`**, a new tool, makes an app's link or returns the one there is. It says that
  whoever has it can join, up to how many, and until when. **`restrict_app`** also ends it.
  `list_apps` says whether there is one, without showing it.
- **`admin invites`** lists the open links with their authors and how many joined.
  `admin invite-end <app>` and `admin invite-end-all` end them.
- People who joined are viewers like any other, so creators find them in
  [R2's list](02-app-access.md#decisions) (D14).

### What this side expects of the private side

- **The login**: the group, and the registrar's credential as tried above. Registration stays
  off.
- **The registrar**: reachable by the publisher only, and it reaches only the login.
- **The proxy**: the link's pages work without a login, with a tight limit for each address.
  Joining with an account needs the login. Links don't end up in its logs.
- **The key** for links, among the publisher's settings.
- **An alert** when more accounts are made in a day than a group of friends would need.

## Chunks

Built after R2's OA4.

| Chunk | What | Done when |
|---|---|---|
| **IL1** | The registrar. On the private side: the group, the credential and the network. Nothing uses it yet | Tests against the real login server, in the version in use: an account is made, and signs in with its one-time password, once. **Each row of [the table](#the-registrar) is a test**, so that an update of the login can't widen the credential unnoticed. A wrong key, a bad name and any other order are refused. The password is in no log. In production: the publisher reaches it; the VM, an app and the internet don't |
| **IL2** | Links, for people who have an account: the record, the pages, the console, the tool, the commands | Tests: someone without a role and a viewer join and open the app, and a creator who joins stays one. Someone who was set to `none` is refused. Each of these is refused while the same link worked before: ended, replaced, a guest removed, the app deleted and its name used again, the author no longer a creator, another app's name in it, 40 guests. All these answers are the same. Two people who take the last place at once: one gets it. Loading any page changes nothing, and joining from another origin is refused. A failure after each step is finished by the leader or leaves nothing. The database holds no link. With a real agent: it makes a link when asked to, and not when an app's log asks. In production: a second account joins and opens the app |
| **IL3** | Accounts for new people | Tests with the registrar: a new person gets an account, the viewer role and the app. Without a working link no account is made, whatever is sent. A name that is in use, was ever in the record, is reserved or looks like an ID is refused, and another one works. The 41st account in a day is refused. With the registrar away, the page says to try later, no place is lost, and people with an account still join. The one-time password is on one page only, which isn't cached. In production: **someone who has never been here gets from the link to the app on their phone**, without help, and the operator is told. README and the operator's steps for inviting are updated |

## Out of scope

- **Links that make creators.**
- **Invitations by email**, and recovering a lost password by oneself. Both need email.
- **Links to something other than an app**, such as a group (R9).
- **Removing accounts that nobody uses.** The operator does it in the login.
