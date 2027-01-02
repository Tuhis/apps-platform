# R16 — Operators invite creators

**Scope**: an operator makes a link that lets a set number of people become creators, one by
default and ten at most. Someone new gets an account on the way. No change to the VM, the
worker, the registrar or OpenFGA's model, and nothing new is needed from the private side.

**Builds on**: [R3's links](03-invite-links.md), whose key, registrar, pages and way of joining
this uses, and [R4's operator's pages](04-new-console.md#the-operators-pages).

**Chunk prefix**: `CL`.

## Why

To invite a creator, the operator makes an account in the login by hand, passes on its password,
and then gives the role. An app's link spares them that for viewers, but
never makes creators. The owner asked for it on 2026-12-31: a link for creators, good for as
many accounts as the operator says.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone new gets from the link to an account that can publish, without the operator doing anything more | CL1 tests, and once in production |
| A link makes as many creators as it was made for, and not one more | CL1 tests, also with several people at once |
| Only an operator can make, see or end such a link | CL1 tests |
| A link that has ended, has run out or is used up lets nobody in, nor does one whose operator isn't one any more | CL1 tests |
| A link gives nobody back what the operator took away | CL1 tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | The registrar's credential can take over the accounts that it made. Is someone new a creator at once, or only after the operator took the account out of the registrar's group? | **At once.** The operator is told to take it out. Waiting would keep the rule of docs/03, but each person would wait for the operator | **At once**, 2026-12-31 (D4) |
| OD2 | May someone who has an account use the link? | **No, new accounts only.** The operator can change the role of the others | **Yes, and it uses up a place**, 2026-12-31 (D3) |
| OD3 | Does a link run out by itself? | **After 7 days** | As recommended, 2026-12-31 |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **A link belongs to the operator who made it, and works only while they are one.** Several can be open. Only its maker is shown the link again. Every operator sees that it is there, and can end it. | As with an app's link and its author. The people who join see whose invitation it is. |
| D2 | **It is made in the console only**, not by a command and not by an agent. Commands list the links and end them. | It needs a name that the invited know, and a command has none. An agent reads what others wrote, and this gives the right to run code here. |
| D3 | **A place is used up by each account that becomes a creator, new or not.** Who is one already uses none. A try that came to nothing gives its place back. | OD2. The number says how many creators there can be more. |
| D4 | **Whoever joins is a creator at once.** If their account came from the registrar, the notification says to take it out of the group for such accounts. | OD1. *This changes [docs/03](03-invite-links.md#containment), which wants that done before.* |
| D5 | **It refuses whom the operator set to `none`, and who was a creator once and isn't any more.** | The operator's decision must outlast a link, as D6 of docs/03 says. |
| D6 | **If the operator changes the role of someone who joined through a link to viewer or `none`, that link ends.** So do all links of someone who stops being an operator, for good. | They would come back through it, with a new account if need be. |
| D7 | **The links are R3's in all else**: a random number in the database and the link computed from it with the key, the same one-time password, the same answer for every link that doesn't work, nothing changed by opening one, and at most 40 new accounts in 24 hours for the links of one person. | One way to join, checked once. What to do after a restore stays the same too: a new key ends these links as well. |
| D8 | **The address is `/join/-/…`.** | The proxy lets `/join/…` through without a login, limits it and keeps it out of its logs already. No app can be called `-`. |
| D9 | **Tables of their own**, not a kind in those of R3. | During an update the release before still runs, and would give those who are joining the viewer role. |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. What is new is that a link can
give someone the right to publish code. The layers in the main README assume that this code is
hostile, whoever wrote it.

| Attempt | What stops it | Shown by |
|---|---|---|
| Guess a link, or change one: another link's ID, or an app's link used as one for creators | The secret is computed from the key, the link's ID, its number and its purpose | CL1 test |
| Make more creators than it is for | Places are counted in the same transaction that takes one | CL1 test |
| Pass a link on | **Nothing** (accepted, as in R3). It has few places and 7 days. The operator hears of each who joins, and can end it and take the role | – |
| Make a link through an operator's browser, as an app that they have open | The console refuses forms from other origins and can't be framed | CL1 test |
| Find out as someone else that there are such pages | The operator's addresses don't exist for others | CL1 test |
| Take over the registrar | **It can take over a creator's account until the operator has taken it out of the group** (OD1, accepted). With it come that person's apps, and the right to publish | – |

## Design

**The operator** finds "Invite creators" on People. The page has a field for how many, which
says 1, and lists the open links: whose, until when, how many places are used, and to its maker
the link itself. Ending one asks first. Making, ending and each joining reach the operator's
phone.

**A person** sees the pages of R3, with other words: "*olga* invites you to make apps here". At
the end they come to the page that says how to connect an agent, not to an app. *Since 2027-01-02* that
is [the guide to their first app](23-first-app.md).

**Joining** goes as [in R3](03-invite-links.md#joining), without the guest: a place is taken,
the registrar makes the account, and then one transaction checks the link and the place again
and records the role. OpenFGA gets it after that, from the leader if need be, and only if it is
still the person's last change of role. A place that is held is free again after ten minutes.

**The record** gets `creator_links` and `creator_joins`. A trigger on the audit log ends the links
of D6, so that it holds for the commands, the pages and the release before alike.

**Commands**: `admin creator-links` lists the open links and the joins that aren't finished.
`admin creator-link-end <link>` ends one.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **CL1** | All of it | Tests: a link for one makes one creator, and a link for three makes three, also if more come at once. 0, 11 and what is no number are refused. Someone new can publish at once, and the notification names the group. Someone without a role and a viewer become creators and use a place, and a creator uses none. Someone set to `none` is refused, and so is a former creator. Each of these is refused while the same link worked before: ended, run out, used up, its maker no operator any more, someone who joined lost their role, another ID or key; all with the same answer as an app's link that doesn't work. An app's secret doesn't open one, nor the other way round. While the account is made: the link ends, or the operator sets `none`; nobody becomes a creator. Between the record and the role: `none` stays, and else the leader finishes it. The same form twice makes one account. The link is in no log or table, and is shown to its maker alone. The pages pass the console's browser tests. In production: a link is made, someone new joins with it and connects an agent, and their account is taken out of the group |

## Out of scope

- **Links that make operators.**
- **Taking the account out of the group by itself.** The registrar's credential
  [can't do that](03-invite-links.md#the-registrar), on purpose.
- **Links by creators for creators.** *2026-12-31: designed since, as
  [R19](19-creators-invites.md), for as many people as an operator allows.*
