# R19 — Creators invite creators

**Scope**: an operator gives a creator a number of invites, ten at most. Each becomes a link
with which one friend becomes a creator. No change to the VM, the worker, the registrar or
OpenFGA's model, and nothing new is needed from the private side.

**Builds on**: [R16's links](16-creator-links.md), whose tables, address, pages and way of
joining this uses, and [R4's operator's pages](04-new-console.md#the-operators-pages).

**Chunk prefix**: `GI`.

## Why

Only an operator can invite creators. A creator whose friend wants to make apps too has to ask
one for a link and pass it on. The owner asked on 2026-12-31 for a way to give creators a
limited number of invites, to hand out themselves.

## What "done" means

| Goal | Verified by |
|---|---|
| A creator with invites gets a friend from a link to an account that can publish, without an operator doing anything in between | GI1 tests, and once in production |
| No creator makes more creators than they were given invites for | GI1 tests, also with several people at once |
| Only an operator gives invites, and nobody has any without that | GI1 tests |
| An operator sees who has invites, and who invited whom | GI1 tests |
| Links of someone who is no creator any more let nobody in | GI1 tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Is a link for one friend, or for as many as the creator says? | **For one.** One that gets around costs one invite, and it is clear which are used | As recommended, 2026-12-31 (D2) |
| OD2 | How does a creator get invites: from an operator for each person, for all creators at once, or by becoming one? | **For each person.** Everyone starts with none | As recommended, 2026-12-31 (D1) |
| OD3 | Is the friend a creator at once, or after an operator approved? | **At once**, as with an operator's link. The operator is notified | As recommended, 2026-12-31 (D5) |
| OD4 | An operator takes the role from someone whom a creator invited. What becomes of the inviter's invites? | **Their open links end, the invites stay.** Else the person could come back through one with a new account | **Nothing changes**, 2026-12-31 (D7) |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **An operator sets how many people someone may still invite, from 0 to 10.** It is the number that is left, not one to add. Everyone starts with 0, also who was invited this way. | OD2. A form that is sent twice gives nothing twice, and 0 takes them back. Creators can't pass the right on, so the circle grows only as far as an operator allows. |
| D2 | **A link is for one person and holds one invite while it is open.** The invite is used up when someone becomes a creator through it. If the link is ended or runs out after 7 days, it can be used again. | OD1. The number says how many creators there can be more, and a link that nobody used costs nothing. |
| D3 | **If the number is set below what open links hold, all open links of that person end.** The page that asks says so. | Otherwise 0 would leave links that work. Choosing which ones end would need a rule that nobody remembers. |
| D4 | **These are R16's links in the same tables, marked as made from an invite.** Such a link works while its maker may publish; an operator's own still needs its maker to be an operator. | One way to join, checked once. During an update, the release before asks whether the maker is an operator, and so refuses these: that errs on the safe side. |
| D5 | **All else is as in R16**: who joins is a creator at once, an account that exists may be used and costs an invite, who is a creator already costs none, who was set to `none` or was a creator once is refused. The limits stay: 20 new links and 40 new accounts in 24 hours for each maker. | OD3. |
| D6 | **If someone stops being a creator, their open links end and their number goes to 0.** Whom they invited stays a creator. | Otherwise, both would be back if they get the role again. The others did nothing, and their person's page shows whose invitation they came by. |
| D7 | **If someone who was invited loses the role, the inviter keeps their links and their number.** The page that asks names the inviter, says how many invites they have left and links to them. | OD4. The operator can then decide about the inviter, too. |
| D8 | **A creator makes links in the console only.** There is no MCP tool, and `list_apps` says nothing about invites. | As D2 of R16: an agent reads what others wrote, and this gives the right to run code here. |

## Considered and rejected

| Option | Why not |
|---|---|
| A link for several people | OD1. In a group chat, whoever is fastest takes the places |
| Invites for every creator, by itself or with a button | OD2 |
| The operator approves each friend | OD3. The number is the approval, given before |
| An invite is spent when its link is made | A link that nobody used would cost one, and the operator would be asked to give it back |
| The way in as a tile beside the apps | The owner, 2026-12-31: it mixes up apps and invites |
| A button that opens the phone's own menu for sharing | The owner, 2026-12-31: copying is enough |
| Making a creator an operator | They could do everything else as well |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. What is new is that people whom
no operator knows can publish code. The layers in the main README assume that all such code is
hostile, whoever wrote it.

| Attempt | What stops it | Shown by |
|---|---|---|
| Make more links than one has invites, also with several requests at once | The open links and the number are compared in the transaction that makes the link | GI1 test |
| Let two people in with one link | R16's count of places, in the transaction that takes one | GI1 test |
| Give oneself invites, or see another creator's links | The number is set on the operator's pages, which don't exist for others. A creator's page shows and ends only their own links | GI1 test |
| Make a link through a creator's browser, as an app that they have open | The console refuses forms from other origins and can't be framed | GI1 test |
| Make a link through a creator's agent | There is no tool for it (D8) | GI1 test |
| Invite oneself with new accounts, to get several people's share of the server | **Nothing stops it** below ten (accepted). The ceilings for all apps together hold, the operator hears of each account, and can take the invites and the roles | – |
| Come back through the inviter's next link after losing the role | The account is refused. **A new account isn't** (OD4, accepted). The operator is shown the inviter, and hears of each who joins | GI1 test for the account |
| Take over the registrar | As in [R16](16-creator-links.md#containment): it can take over a new account until the operator has taken it out of the group. With this there are more such accounts, and the notification asks for it each time | – |

## Design

Mockups from before it was built, made with the console's own styles.

![The end of a creator's Apps page with invites, and in dark with none left; the page with a new link, in dark with someone who joined, and with no invites left](19-creators-invites/creator.png)

![The operator's list of people, a creator's page in dark, setting the number, and changing the role of someone who was invited](19-creators-invites/operator.png)

**The operator** finds the number on a person's page under People, if they are a creator: "May
invite 3 more creators", and how many of these have an open link. Changing it asks first and
reaches the operator's phone. A person's page also says who invited them, and lists whom they
invited. "Invite creators" shows creators' links among the others, and every operator can end
them there. On top it says how many invites are out in all.

**A creator** with invites finds "Invite a friend" in a row of its own below their apps. A
creator who has none left, but through whose invites somebody joined, finds "Your invites" there
instead, so that they still see who came. For everyone else there is no row. A creator without
an app finds it on the page that they get in place of the list. It leads to `/invites`:

- "You can invite 3 friends", without those whom an open link waits for, and a button that makes
  a link.
- The open links, each with its address to copy, until when it works, and a button that ends it.
- Who joined through one, and when.

The page says what the link does: whoever has it can make an account and publish apps here, so it
goes to one person and not into a group. With no invite left it says so, and that an operator can
give more. While links are switched off, it says that. Who gets invites isn't told by the
platform, which sends no messages: the operator tells them.

**The friend** sees R16's pages: "*olga* invites you to make apps here".

**The operator hears** of each who joins, by whose invitation, and how many invites that person has
left. Making and ending a link is in the audit log only: up to ten people may do it often, and
nothing has happened yet.

**The record**: `users` gets the number that is left, 0 by default, and `creator_links` whether a
link was made from an invite. The number falls by one in the transaction that records the new
creator. What can be made is the number less the open links that nobody has used. So nothing has
to be given back when a link ends, runs out or a try fails. A trigger on the audit log does what
D6 says, so that it holds for the commands, the pages and the release before alike.

**After a restore** of the publisher's database, numbers are as they were at the backup, and
invites used since are there again. The steps of [docs/03](03-invite-links.md#joining) end the
links. The operator then looks through the numbers, too.

**Commands**: `admin creator-invites` lists who has invites, and `admin creator-invites <user> <n>`
sets the number. `admin creator-links` says which links were made from an invite.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **GI1** | All of it | Tests: a creator given 2 makes two links and not a third, also if three are asked for at once. Through each, one person becomes a creator and can publish, and a second is refused. Each joining lowers the number by one. A link that was ended or ran out, and a try that failed, cost nothing, and a new link can be made. Someone with an account uses up an invite, a creator who opens the link doesn't, and the link still works for another. Who joined has 0. 11, -1 and what is no number are refused, and so is giving invites to someone who is no creator. Setting the number below the open links ends them, and at or above it leaves them. **Each of these is refused while the same link worked before**: ended, number set to 0, its maker made a viewer or `none`, also between the account and the role. If the maker gets the role again, the link stays closed and the number 0. When someone invited loses the role, the inviter's links and number stay, and the page that asks named the inviter. An operator's own links work and end as before, and need no invites. Someone without invites, a viewer and someone without a role get nothing at `/invites` that makes a link, and nobody can see or end another creator's. A form from another origin is refused. No MCP answer has a link or the number. The release before refuses such a link. The row on the Apps page is there with invites, and with none left if somebody joined, and else not. The pages pass the console's browser tests. README, D8 of [docs/01](01-roles.md) and D20 and the addresses in [docs/04](04-new-console.md) are updated. In production: a creator gets an invite, a friend joins with it, the notification names both, and the account is taken out of the group |

## Out of scope

- **Invites for all creators at once**, or more of them with time (OD2).
- **A name or note on a link**, to remember whom it is for. Worth adding if people mix them up.
- **Asking the operator for more invites** in the console.
- **Taking back everyone that somebody invited, in one step.** Their person's page lists them.
