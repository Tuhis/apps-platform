# R22 — Sharing within a click or two

**Scope**: a panel in the console where an app's author chooses who can open it. It opens from
Apps and from the app's page, and replaces the page of its own that this had. No change to the
VM, the worker, OpenFGA's model or the MCP server, and nothing is needed from the private side.

**Builds on**: [R2's guests](02-app-access.md), [R3's links](03-invite-links.md) and
[R4's console](04-new-console.md).

**Chunk prefix**: `SP`.

## Why

The way to share an app was a link in a card below the charts, which led to another page. From
Apps, adding someone took four clicks and a scroll, and copying the invite link three clicks.
The owner asked on 2027-01-02 for something more prominent, with as few clicks as possible.

## What "done" means

| Goal | Verified by |
|---|---|
| From Apps, someone who is a guest of another app of one's own is added with two clicks, and the invite link is copied with two, also if there is none yet | `SP1` browser tests |
| Apps and an app's page show who can open an app, without a click | `SP1` tests, and a look at the pictures |
| Everything that could be changed before still can be, also without the script | `SP1` tests, with R2's and R3's |
| Only an app's author gets its panel, and nobody else learns from it whether there is such an app | `SP1` tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Where does sharing go? Shown as four mockups: at the top of the app's page, behind a button there, in a column beside the charts, or on Apps | On Apps, and at the top of the app's page | **On Apps, and behind a button on the app's page**, 2027-01-02 |
| OD2 | May the panel suggest people? | **Yes**, guests of one's own other apps. An author sees everyone in the list already ([R2](02-app-access.md#decisions), D14) | Asked 2027-01-02. The owner said to build it with this in front of them |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **One panel, in two places.** On a wide screen it hangs from the button that opened it, and on a phone it comes up from below. | One thing to learn, to build and to test. |
| D2 | **The server draws the panel, and its address says that it is open**: `/?share=<app>` and `/apps/<app>/sharing`. Opening and closing it are links. | It works without the script, as all of the console does ([R4](04-new-console.md#decisions), D7), and the addresses that agents give out still work. The script would otherwise need to make HTML from text, which D8 there forbids. |
| D3 | **A change comes back to the panel where it was made**, with what was done. | One often adds several people. |
| D4 | **The field has the focus when the panel opens, but its list waits** for a key or a tap. | One can type at once, and the list doesn't hide the suggestions. |
| D5 | **At most three people are suggested**: those who are guests of the most other apps of this author. Each is shown with the username too. | One click instead of typing. Anyone can choose what they are called, but not take another's username. |
| D6 | **Opening an app to everyone still asks on a page of its own.** | R2 decided that. It lets in people whom the author may not know yet. |
| D7 | **"Copy link" stands for the link**, which the panel shows only without the script or if copying fails. If there is none, the same button makes one first. *Revised 2027-01-02, as the owner decided:* making one had a button of its own. | The link is long and nobody reads it. Whether there is one already doesn't matter to whoever wants to send it, and it lets nobody in until it is sent. |
| D8 | **While the panel is open, the page doesn't load again by itself.** | It would under one's hands. |
| D9 | **The panel says whether the link is active**, and for how many more people, with the dot that an app's state has. **On Apps, a green sign marks each app that people can join by link now.** *Added 2027-01-02, as the owner chose from mockups.* | "Copy link" looks the same with and without a link. One works until it is ended, and is easily forgotten. |

## Considered and rejected

| Instead | Why not |
|---|---|
| Keeping the page, with a better link to it | One more click, and the app is out of sight |
| Fetching the panel with the script | See D2. It would also need a second way without the script |
| All the forms of every app on Apps, hidden until one opens them | Every visit would ask OpenFGA about each app |
| A switch for the link, in place of "End the link" | Off and on again would look as if it brought the same link back. It makes another, and whoever has the old one is locked out |

## Containment

Nothing changes for an app. The panel sends the forms that the page sent, to the same addresses,
with the same checks: the console refuses requests from other origins and can't be framed, and
loading a page changes nothing. Someone else's app and one that doesn't exist get the same answer
at the new address too (`TestSharingOnApps`).

## Chunks

| # | Chunk | Acceptance |
|---|---|---|
| **SP1** | The panel in both places, who can open an app on both, the suggestions, and "Copy link" | Tests: every change works from both places and comes back there. Another creator, a viewer, a former creator and someone without a role get no panel. Whether the link is active is told in both places, and changes at once when copying makes one. Suggested are only people who can be added, from one's own apps, the most frequent first. Browser tests, with and without the script: the two clicks above, closing it by the cross, by a click beside it and by Escape, and all of it can be reached at 320 pixels and above. The gallery's checks hold for the panel's samples. In production, the owner shares an app from Apps |

## Out of scope

- **Hearing of a shared app**: [R14](../ROADMAP.md#r14--hear-of-shared-apps-and-leave-them).
- **An operator's forms** keep their page: operators don't share often.
