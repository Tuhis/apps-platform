# R23 — The first app

**Scope**: a guide in the console that takes a new creator from the invitation to an app of their
own that they have opened: one step at a time, and it notices by itself when a step is done.
Their agent is told that it is their first app. No change to the VM, the worker, OpenFGA's
model or the login, and nothing is needed from the private side.

**Builds on**: [R4's console](04-new-console.md) with its way of following what changes, and the
pages that [R16's](16-creator-links.md) and [R19's links](19-creators-invites.md) lead to.

**Chunk prefix**: `FA`.

## Why

The owner asked on 2027-01-02 for a smoother start, which holds a new creator's hand from
setting up the agent to the first published app. Today everybody gets the same page, and it
leaves them alone in these places:

- It shows the steps for three agents at once, seven facts, and one example. It doesn't ask which
  agent one has, or say what to do without one.
- Nothing says whether connecting worked. The page looks the same before and after, and so
  does an agent whose sign-in was forgotten.
- Claude Code needs two commands, then `/mcp`, a choice from a list and a sign-in. Since
  then it can do all of that with two commands in one paste ([checked](#what-was-checked)).
- The example can't be copied, and there is nothing for someone without an idea.
- While the first app is built, the person sees only what their agent happens to tell.
- The agent doesn't know that it has a beginner before it.

How many new creators give up, and where, isn't known: nothing records it.

## What "done" means

| Goal | Verified by |
|---|---|
| Someone who has never been here gets from the invitation to their own open app with the guide alone | `FA3`, with a real person |
| There is one thing to do at a time, and the page goes on by itself when it is done | `FA1` and `FA2` tests |
| With Claude Code, connecting takes one paste and one sign-in | `FA1`, tried with a new configuration |
| Someone without an agent is told what to do | `FA1` tests |
| An agent treats a first app as one, and shares no more than before | `FA3`, with a real agent |
| A creator who knows their way isn't bothered | `FA1` and `FA2` tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Is this the right form: one guide on the first page, with one step open at a time ([mockup](#the-guide))? | **Yes** | **Yes**, 2027-01-02 |
| OD2 | What do we tell someone who has no agent? | **Claude in the browser.** Nothing to install, no terminal, and its plugins and connectors are also on the free plan, by its documentation. Whether the free plan's limits are enough for a first app has to be tried in `FA1` | **As recommended**, 2027-01-02. The guide doesn't promise that a free account is enough, as that wasn't tried yet |
| OD3 | May the publisher note when someone's agent first got in, and show operators on People who has none connected yet? | **Yes, the time only**, not which agent. The guide needs it, and it tells the operator whom to help | **Yes**, 2027-01-02 |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **The guide is the first page of a creator who has no app yet**, in place of the steps there now. "Your agent" in the menu keeps the steps for every agent, and the facts. | It is where they arrive anyway. Whoever connects a second agent later doesn't want a guide. |
| D2 | **Four steps: choose your agent, connect it, ask for an app, open it.** Done ones shrink to a line, and later ones are only named. | One sees how far it is, and has one thing to do. |
| D3 | **The server draws each step. What one has chosen is in the address** (`/?agent=claude-code&idea=vote`), and only values that we know count. | It works without the script, as all of the console does, and nothing has to be stored. |
| D4 | **What is done is read from what happened**, never from a click on "Next": an agent of theirs got in, an app exists, it is live. Whoever connected an agent without the guide starts at the third step. | A click would say that it worked when it didn't. |
| D5 | **"Connected" means that `/mcp` has accepted a request from this person**, after the check of their role. The first time is kept in a new column of `users`. Whoever has created an app counts as connected. | It is the only proof that installing, signing in and the role all worked. It says "connected", not "online": an agent that is closed looks the same as one that is gone. |
| D6 | **While it waits, the page asks every 5 seconds**, as it does during a build, and not while it is hidden. | One comes back from the sign-in and sees that it worked. |
| D7 | **Three ideas and "My own idea", each a text to copy.** They are small apps that are better with friends, and work with the templates. Each says that it is the person's first app here. | The hardest step without an idea is the blank field. The texts are ours, so nothing of a stranger's gets to an agent. |
| D8 | **The server tells the agent, too**: as long as the person has never had a live app, `list_apps` and `create_app` say so, with what to do. The plugin's skill has the longer version. | It reaches agents without our plugin, and whoever writes their own text instead of copying ours. |
| D9 | **After the first app is live, the guide shows its last step for a day**: open it, choose who else can, and how to ask for a change. It ends at once when the app is shared, gets an invite link, has a trouble that the list tells about, or when there is a second one. Once it was shared or there was a second one, it never comes back, also if all apps are deleted: then the page is the one of Your agent. | The first good moment is opening it. Sharing is why one makes an app here, but it is theirs to do. |
| D10 | **Three facts stay in the guide**: only you can open a new app, the operator can read what apps store and print, and there are no backups. | One should know them before the first app, not after. |
| D11 | **Each agent has "It doesn't work"**, closed, with the few things that go wrong: an old version, a missing program, a work account whose owner decides, and having signed in as someone else, with the name that they have here. | Help where one is stuck, out of the way of the others. |
| D12 | **What one pastes into a terminal is one line**, with `;` between commands. | Tried on 2027-01-02: of two lines pasted at once, `claude plugin install` took the second for its own input, and it never ran. `;` works in PowerShell too, and `&&` not in its older version. |

## Considered and rejected

| Instead | Why not |
|---|---|
| A tour with bubbles over the console | There is nothing to show yet. What is difficult happens in another program |
| One long page with every step open | That is what there is now |
| A button that opens Claude Code with the text filled in (`claude-cli://`) | It does nothing until Claude Code has been used once on that computer, and a browser doesn't say that it failed. New people are just those |
| A link that adds the plugin to Claude in one click | We found none in its documentation. The guide links to its Plugins page |
| A script of ours to run, `curl … \| sh` | Two commands do it, and nobody should learn to run such a thing |
| An example app made for everyone at the start | It would show our app and leave connecting for later. It would also use up one of 5 |
| Sharing as a fifth step | It would push people to share before they have looked. R2 wants it asked for |
| An email or message to those who stop halfway | The publisher sends nothing to creators, and the operator can just ask them (OD3) |

## Containment

**Nothing changes for an app**: no new way in or out of a container, so
`nixos/tests/isolation.nix` and `worker.nix` need no new case.

| Attempt | What stops it | Shown by |
|---|---|---|
| Put words into the guide with a link, such as another command to paste | `agent` and `idea` choose among our own texts, and are never shown | `FA1` test: unknown values give the first step |
| Get an agent to share by way of the new texts | They say that sharing is for the person to ask for. Claude Code and opencode still ask before `share_app` and `invite_link` | `FA3`, with a real agent |
| Appear as connected without the right to publish | It is noted after the check of the role | `FA2` test |
| Learn from the guide about someone else | It is about oneself. People is for operators only | `FA2` test |

## Design

### The guide

The states on a phone, as built: choosing, connecting Claude Code,
connecting without having an agent, asking, building, and live.

![The guide's six states on a phone](23-first-app/guide.png)

| Step | Shows | Done when |
|---|---|---|
| Choose your agent | Claude Code, Claude in the app or browser, opencode, "I don't have one yet" (OD2) | One is in the address, or one is connected |
| Connect it | Only that agent's steps, "Waiting for your agent", and "It doesn't work" | D5 |
| Ask for an app | The ideas, the text to copy, and "Waiting for your app" | There is an app |
| Open it | The app's icon and state. If the first version failed: that the agent knows why, and a text to copy that asks it to go on | D9 |

On a phone, the terminal agents say that one continues on the computer, and the console's address
to open there. Claude works on the phone itself.

With apps shared with them, a new creator sees those first, as
[R5](05-shared-with-you.md#decisions) decided (D9 there), and the guide below. The pages after joining lead
to the guide instead of `/connect`.

### What the agent is told

`list_apps` and `create_app` add, until an app of the person's has been live:

> This is the person's first app here. Keep it small. Ask at most two short questions, and
> choose the rest yourself. Say in plain words what you are doing and how long it may take. Once it is live, give
> them the address, say that only they can open it, and suggest one thing to try and one that
> you could change. Tell them that they can share it, but don't do it unasked.

The skill says how: start from a template, choose the name oneself, don't ask about frameworks,
Docker or versions, and if deploying fails, fix it and say so in a sentence, without the output.

### What was checked

On 2027-01-02, with Claude Code 2.1.358 and an empty configuration:
`claude plugin install ioio-vibe --marketplace Tuhis/apps-platform` added the marketplace
and the plugin without a question. `claude mcp login plugin:ioio-vibe:ioio-vibe` after it, pasted as one line,
gave the address to sign in at. Signing in itself needs a person, and was **not** tried. The first needs 2.1.292,
[by its documentation](https://code.claude.com/docs/en/discover-plugins). Claude's steps are from
[its documentation](https://claude.com/docs/plugins/overview), and weren't followed yet.

### With a real agent

On 2027-01-02, Claude Code with Sonnet and the plugin as built, against the publisher with the worker
of its tests, one run for each idea. It couldn't be asked back, so how many questions it asks in a real
conversation is seen only for the last:

| Idea | What happened |
|---|---|
| A vote, Who brings what, Scoreboard | An app was live after 1.5 to 2 minutes, without a question. Each was told of as the texts want: the address first, only you can open it, something to try, something to change. Nothing was shared and no link was made, only offered |
| My own idea | It asked what the idea is, and who will use it, and created nothing |

## Chunks

| # | Chunk | Acceptance |
|---|---|---|
| **FA1** | The guide, with what the publisher knows already: whether there is an app, and its state. Shorter steps for Claude Code, there and on Your agent | Tests: each state has its page. Unknown values in the address give the first step. A creator with an app sees no guide, except as D9 says, nor does one who has deleted all theirs, a viewer or a former creator. Shared apps come first. Everything works without the script. The gallery's checks hold for the new samples, at 320 pixels too. By hand, up to a live app: Claude Code with an empty configuration, Claude in the browser on a free account, and opencode |
| **FA2** | Noticing that an agent is connected, and showing it to operators | Tests: the first accepted request is noted once, and a refused one isn't. The guide goes on by itself after it, and starts at the third step for whoever was connected before. Whoever has made an app counts as connected after the migration. The release before works with the new column. People shows who has no agent yet, to operators only |
| **FA3** | What agents are told | Tests: the words are there until the first app is live and never after, also if it is deleted, and in no one else's answer. With a real agent and each idea's text: an app is live after at most two questions, and nothing was shared. **Someone who has never been here** gets from an invitation to their open app with the guide alone. Where they stopped or asked is written here |

*2027-01-02:* all three are built together, so the second step never needed a way to go on by hand.

## Out of scope

- **Other agents** than the three that the console explains.
- **Agents' first use of the more advanced things**, such as secrets or a computer of one's own ([R20](20-home-apps.md)).
- **A guide for viewers.** They have nothing to set up.
