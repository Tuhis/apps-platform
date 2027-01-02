# R21 — People as the login knows them

**Scope**: the publisher learns from the login, Keycloak, who there is: names, email addresses, and
who was disabled or removed. Today it knows only what the proxy told it when somebody last opened
the console. No change to the VM, the worker or OpenFGA's model.

**Builds on**: [R2's guests](02-app-access.md) and its list of whom one can add, and
[R3's registrar](03-invite-links.md#the-registrar), which alone has credentials for the login.

**Chunk prefix**: `PL`.

## Why

An author, or their agent, can only share an app with someone who has opened the console or joined
through a link. Names are as old as that person's last visit, and email addresses aren't known at
all, so "share it with juho@example.com" can't work. And an operator who
closes an account does it in two places: the login, and the role here. The owner asked for both on 2027-01-02.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone with a role can be added before their first visit, by username, name or checked email address | `PL2` tests |
| A change in the login is known here within ten minutes | `PL2` test, and once in production |
| Whoever is disabled or removed in the login loses their role here, without anyone doing it by hand | `PL3` tests |
| A broken, partial or empty answer takes nobody's access | `PL3` tests: each such answer beside a whole one that does |
| The publisher still has no credential for the login, and the new one can change nothing there | `PL1` tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | A copy that is kept up to date, or a question to the login each time? | **A copy**, and one more look when a name fits nobody | **The copy**, 2027-01-02 (D1) |
| OD2 | May the publisher's database, and so its backups, have email addresses? | **Yes**, of people with a role only | **Yes**, 2027-01-02 (D3) |
| OD3 | Does an address count that the login hasn't checked? | **No.** The login sends no email, so somebody can enter another's address and be let in instead of them. Until it can send email, the operator marks an address as checked in the login, by hand | Open |
| OD4 | What happens here to someone who is **disabled** in the login? | **Their role becomes `none`**, as if the operator had set it (D5). Enabling the account again doesn't give it back: the operator does, knowingly. The alternative is a pause that ends by itself. That is a second kind of "no access", which every page and check would have to know | Open |
| OD5 | And to someone who is **removed** there, or from the groups that we may see? | **The same**, after three listings in a row without them. Disabling stays the way to close an account, as [R3](03-invite-links.md#containment) says: a deleted one frees its username | Open |
| OD6 | And to their apps? | **They stay as they are, and the operator is told which there are.** Others may use them, and there are no backups. So nothing is ever deleted by itself. The operator stops or deletes them | Open |

## Decisions

Those that rest on an open question say so.

| # | Decision | Why |
|---|---|---|
| D1 | **The leading publisher asks for everyone each five minutes, and keeps a copy.** If a name or address fits nobody, it asks once more, at most once a minute for all, and looks again. Without an answer it goes by what it has. | The console shows people on many pages, and our rules for names ([R2](02-app-access.md)) need everyone at hand: whole words, no accents, and whether a second person fits. |
| D2 | **The registrar makes the list, with a credential of its own that can only look at accounts**, and only at those in the groups that use this platform. | The publisher can't reach the login and should stay so. The credential that makes accounts reaches only those made through links, and shouldn't reach more. |
| D3 | **The publisher keeps only people who have a role**: ID, username, full name, address, whether that is checked, and whether the account is disabled. | It needs nobody else, and the login may have accounts that have nothing to do with this. |
| D4 | **The copy is apart from the record of who has visited.** | A first visit is noted and notified, and that must still happen. |
| D5 | **The login can take access away here, and never give it.** Taking it is `admin role <who> none`, with all that this does already: links end, places on guest lists don't count, and the audit log says why. | Whoever controls the list could otherwise make creators. And there is one way to lose a role, not two. *Rests on OD4 and OD5.* |
| D6 | **Nothing is taken on a doubtful answer.** A listing counts only if it is whole. Someone must be disabled in two listings in a row, or missing from three. Who was never on a listing can't go missing from it. If more than three people would lose access within a day, none of them does, and the operator is asked. Operators never lose it by themselves: that is only reported. | A changed permission, a renamed group or a restored login looks like many people leaving. *Rests on OD4 and OD5.* |
| D7 | **Addresses are only for finding people.** Neither the console, agents nor apps are told one. | Nobody needs to see it. Who knows an address can learn whose it is, if its owner has a role here. |
| D8 | **Without its settings all is as today.** | A release must work before the private side has the credential. |

## Considered and rejected

| Option | Why not |
|---|---|
| Asking the login at each use | Fresher, and no addresses in our database. But the login's search has other rules than ours, so we would ask for everyone anyway, and each page with names would wait for it |
| The proxy sends the address to the console in a header | It is known only after a visit, says nothing of who was disabled, and the proxy must keep it from apps |
| The login tells us of each change | As far as we know it needs an extension in the login, which R3 rejected, and a full list now and then all the same |
| The publisher has the credential | D2. It handles friends' files |
| Deleting a removed person's apps | There are no backups (OD6) |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case. The access check stays as it is.

| Attempt | What stops it | Shown by |
|---|---|---|
| Take over the publisher | It can read the list, of which it has most already. It can't change an account | `PL1` |
| Take over the registrar | In addition to what it can do today, it can read the accounts in those groups and take the role of three people a day. It can't give one | `PL3` tests |
| Enter somebody else's address in the login | It doesn't count until it is checked (OD3) | `PL2` test, with a checked one that is found |
| An agent is told something through a name | Names are marked as untrusted | `PL2` test |
| The VM reaches the registrar | The layers that keep it from everything private | `PL1`, from the VM |

## Design

**The registrar** takes a third order, `POST /people`. It reads all pages of the accounts in the
groups that a setting names. The answer says that it is whole, or is an error, never a part. It
logs how many there are, and no names or addresses.

**The publisher** has a table for the copy, and replaces it in one transaction. Whom one can add is
then everyone in it who has a role and isn't disabled, and, without the settings, as today. An
address fits whole, in any case, and never by a name that somebody chose. Two people with one
address are two matches, so nobody is added. Two metrics: how old the last whole listing is, which
needs an alert, and how many people wait for the operator's decision (D6).

**The private side** makes the credential, the groups and the settings, and lets nothing but the
publisher reach the registrar, as today.

**To be tried first**, as `PL1` depends on it: whether Keycloak's permissions, in the version in use,
can limit looking to some groups without the right to change anything, and what its answer looks like
when that right is missing. An empty list instead of a refusal is what D6 must survive.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **PL1** | The registrar's list | Tests against a real Keycloak: the list has everyone in the groups, over several pages, disabled ones too, and nobody else. The credential can't change, make or delete an account, or read one outside the groups, each beside the same request by one who may. If the login fails on any page, there is no list. Without the publisher's key it is refused. From the VM it can't be reached |
| **PL2** | The copy, and finding people by it | Tests: someone with a role who never visited is added by username, name and checked address, and gets in; their first visit is still notified. Someone without a role isn't kept. An unchecked address finds nobody. A new name counts after the next listing, and a name that fits nobody causes one more listing, once a minute at most. Without an answer, people are found as before. In production, someone is added before their first visit |
| **PL3** | Disabled and removed people lose their role. Needs the answers to OD4 to OD6 | Tests: someone disabled is refused by an app, `/mcp` and the console, and their links let nobody in, while another person still can. So for someone removed. Each of these takes nothing: an empty list, half of one, an error, one listing without somebody. Four at once take nothing and are reported, and so is an operator. Enabling the account gives nothing back. Their apps and data are still there. In production, once with a test account |

`PL1` and `PL2` can be built before OD4 to OD6 are answered, and `PL2` needs OD3.

## Out of scope

- **Making, changing or disabling accounts from here.**
- **Roles from the login's groups.** D5: the login gives nobody access.
- **Email from the platform**, and checking addresses ourselves.
- **Ending sessions in the login.** Disabling an account is the login's business. Here each request is checked.
