# R20 — Apps on your own computer

**Scope**: a creator connects a computer of their own, such as a home server, a Raspberry Pi
or a desktop with Linux, and agents publish apps to it as they do to the platform's VM. A new
program for that computer, a relay, several places to run in the publisher, and a default for
each person. No change to the VM or its worker.

**Builds on**: the worker's API and its rules for a deployment, [R12's sealed
secrets](12-durable-secrets.md), and [R17's prepared images](17-faster-builds.md).

**Chunk prefix**: `HC`.

Words used here: the **cloud** is the platform's VM. The **home worker** is the new program on
a creator's computer.

## Why

The owner asked on 2026-12-31 what it would take to let users connect their own compute, and
chose on 2027-01-01 among the ways: agents should be able to publish new apps to a creator's own
Raspberry Pi, home server or desktop. It isn't about capacity, as the VM has room. It is about
running apps on hardware that one owns, with the same login, sharing and agents.

## What "done" means

| Goal | Verified by |
|---|---|
| An agent publishes an app to a connected computer with the tools it has, and is not told where unless the person wants something else than their default | HC4 tests, and HC6 |
| Nothing has to be opened in the home's router | HC2 test: the computer refuses every connection from outside |
| Neither an app nor a build step reaches the home network or the computer itself, unless the computer's owner allowed it there (D15) | HC3 tests, each refusal paired with a container elsewhere that does reach it |
| A build has no more rights on the computer than an ordinary user | HC3 tests |
| A computer that is away holds up only its own apps | HC1 tests |
| A computer can affect no app but those placed on it | HC1 and HC2 tests |
| An update installs only what this repo's release workflow built | HC5 tests |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | Is a container enough between an app and a creator's own computer? Whoever breaks out of it is on that computer and in the home network | **Yes**, if connecting a computer says so plainly. Only its owner's own apps run there | 2027-01-02: **Yes, with a warning** |
| OD2 | Who may connect a computer? | **Creators to whom an operator gave it, one computer each**, as with [R19's invites](19-creators-invites.md) | 2027-01-02: **Creators an operator approves, for now.** How many computers is set for each person, and starts at 1 |
| OD3 | May an app on a home computer be shared with others? | **Yes, as any app.** Visits go through the platform, so others don't learn the home's address. The computer's owner can see what visitors send, as an author already can | 2027-01-02: **Yes** |
| OD4 | Who signs a release of the home worker? | The owner, with a key that GitHub doesn't have, as whoever gets into the GitHub account could otherwise install a program of theirs on every connected computer | 2027-01-02: **GitHub, fully automatic**, without an approval for each release |
| OD5 | Does the home worker update itself? | **Yes, unless the computer's owner turns it off** | 2027-01-02: **Yes, with an off switch** |
| OD6 | How many apps may one have at home? | **10, besides the 5 in the cloud.** They use the creator's own memory and disk, but names and visits are the platform's | 2027-01-02: **10**. They are counted for the person, on all their computers together |
| OD7 | What is the smallest computer to support? | 2 GB of memory, until HC6 has measured real ones | 2027-01-02: the owner has a Raspberry Pi 5 and an older one with **1 GB or less**. 1 GB is the aim, and HC6 settles it |
| OD8 | May apps reach devices at home, such as a printer? | Later, as an item of its own | 2027-01-02: **The computer's owner can change the firewall rule or turn it off**, in a file on the computer (D15) |
| OD9 | What if the computer is away when an agent deploys? | **Refuse, and say why** | 2027-01-02: **Refuse** (D12) |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Docker on the computer, not a VM of ours.** | A VM takes 3 to 4 GB. The owner asked for something lighter, 2027-01-01. What it costs is under [Containment](#containment) |
| D2 | **The home worker is a program of its own**, `cmd/home-worker`, and answers the part of the worker's API that the publisher needs for an app. | The worker relies on the VM nearly everywhere: gVisor, disk quotas, slices, the journal, Caddy. What is alike, such as sealed secrets, Docker's API and checking a built image, is shared as packages |
| D3 | **The home worker decides how a container is confined.** An order says which source and which app. There is no field for a limit, a mount, a port, a privilege or an option of Docker's, and an order with one more is refused. *Revised 2027-01-02, with HC3: it was to say how much memory too, which D4 leaves to the computer.* | As in the VM. It is what limits someone who has taken over the publisher |
| D4 | **Limits for all apps together are set on the computer only**: memory, processor, disk. The platform sees them and can't raise them. | The computer does other things too, and it isn't ours |
| D5 | **Builds use rootless BuildKit, always.** There is no way back to a privileged builder or to `docker build`. If the rootless one can't start, connecting the computer fails and says why. | The owner, 2027-01-02: "sounds like must have". A privileged builder can read the computer's disk, and a step of a plain `docker build` reached the home network ([measured](#the-builder-measured)) |
| D6 | **Apps and builds reach the public internet only, unless the computer's owner changes that (D15)**, by a firewall rule of our own on the computer, with the VM's rules: ports 80 and 443 and two DNS servers, no private address, not the computer, not each other, and no IPv6. The installer sets it up, and the owner has nothing to do. | Without it, each app is inside the home network. The rule matches only our own networks, so other containers keep what they have |
| D7 | **No rule, no apps.** Docker starts none of them by itself: the home worker does, after it has seen the rule in place, and it starts again what crashed. It looks every 5 seconds. If the rule was away, it loads it and starts all apps again, as the rule looks only at new connections. If it can't be loaded, apps and builds are stopped. Only D15's file turns it off. *Revised 2027-01-02, with HC3: the rule was to be loaded before Docker starts, and looked at each minute.* | It is gone after a reboot, or when another firewall empties nftables. An order of starting only says what comes first, not that it worked. What it costs: if the home worker isn't running, an app that ends stays down |
| D8 | **The computer makes its keys when it is connected, and they never leave it**: one to prove who it is, one for secrets. The publisher seals an app's secrets for the computer that the app is on. | No key of the cloud's goes to a home. If the computer is lost, its secrets have to be entered again |
| D9 | **The computer opens the connection, to a relay.** The publisher's orders are encrypted between it and the home worker, which each know the other's key. The relay can't read or change them. | Home networks let nothing in. The relay is what everybody can reach, so it gets the least trust |
| D10 | **Each person has a default place for new apps: the cloud, or their computer.** It is the cloud until they change it, in the console only. Connecting a computer asks whether it becomes the default. | The owner, 2027-01-02: apps should be made without asking each time where to run |
| D11 | **`create_app` takes an optional `run_on`, and agents are told to leave it out** unless the person said where. Its answer names the place, and so does `list_apps`. | An agent that asks each time is what D10 avoids, and one that chooses by itself would surprise |
| D12 | **An app never changes place by itself.** If its computer is away, a deployment is refused, and the answer says since when it is away. It doesn't go to the cloud instead. | Else an app that somebody wanted at home would be in the cloud, without its data. Moving one is [out of scope](#out-of-scope) |
| D13 | **GitHub's release workflow signs releases, and the home worker installs nothing else** ([how](#signed-releases)). Revised 2027-01-02: it was to be the owner's own key. | OD4. No key to look after and no step by hand. What it costs is under [Containment](#containment) |
| D14 | **Linux first**: Debian 13, Raspberry Pi OS with 64 bits, and Ubuntu from 24.04, on x86 and ARM. | Both the rule and the builder are Linux's own. Docker on Mac and Windows runs in a hidden VM, where neither has been tried |
| D15 | **The computer's owner can open the rule or turn it off for apps, in a file on the computer** ([how](#the-firewall-rule)). Neither the publisher nor an agent can change it. The console shows what is open. | OD8. It is their network. An order that could do it would give whoever takes over the publisher every home network |
| D16 | **How many computers a person may connect is a number that an operator sets for each person.** It is 0 until they are approved, and then 1 unless set otherwise. | OD2 |
| D17 | **BuildKit's cache is kept on the computer, and all apps there share it**, as on any computer with Docker. It has a limit, and its owner can empty it. *Revised 2027-01-02: for some hours nothing was to be kept.* | The owner, 2027-01-02: it is the person's own machine. In the cloud nothing is kept ([R17](17-faster-builds.md#decisions)), and that stays. What it costs is under [Containment](#containment) |
| D18 | **All that goes into a release is pinned in this repo, by version and digest, and Renovate raises it.** A release is made when something changed, and never on a schedule. *Revised 2027-01-02: it was to be made every week too.* | The owner, 2027-01-02. What a release has in it can be read in the repo, and a new Go is tested in a pull request like any change. In return, a fix in Go waits until that pull request is merged |
| D19 | **The computer uses its code at the publisher, not at the relay**, and gets the publisher's key in the answer. *Added 2027-01-02, with HC2.* | Otherwise the relay could put its own key in the place of the publisher's, and give orders after all |
| D20 | **The relay keeps nothing on disk.** The publisher tells it which computers and apps there are, every few seconds and after each change. *Added 2027-01-02, with HC2.* | Nobody who was cut off comes back through an old file. In return, computers can't connect after a restart of the relay while the publisher is away too |

## Considered and rejected

| Option | Why not |
|---|---|
| A VM of ours on the computer, with gVisor in it | The strongest: a rule outside the VM held even against root in it, when tried. But it takes 3 to 4 GB, which most Raspberry Pis don't have to spare |
| gVisor directly on the computer | It refuses to start on a Raspberry Pi 5's usual kernel, whose memory pages are 16 KB. It can become an option where it runs |
| Nothing kept between builds, as in the VM | It would keep a bad package in one app's build from reaching the next one. But `python` and `node` would download their base images each time, or the release would have to bring those too (D17) |
| Only a connection, to something that the user runs themselves | The smallest, but agents couldn't publish. Not what is wanted, and may become an item of its own |
| Rented servers | The owner, 2027-01-01: it is about people's own machines |
| A pool where friends run each other's apps | Whoever owns the computer can read the secrets and data of every app on it |
| Plain `docker build` | Its steps run in Docker's own network, outside our rule. One reached the home network |
| BuildKit in a privileged container | It read the computer's disk |
| Docker's older builder | It keeps to our network without privileges, but is deprecated |
| Building in the cloud | An ARM computer needs its own builds, and others' builds would wait behind them |
| A cache that build steps write to (`--mount=type=cache` in the templates) | As fast for Go, 7 s, but in the cloud it would hide the libraries that [R17](17-faster-builds.md) prepares |
| Releases signed by the owner, with a key that GitHub doesn't have | It was recommended, as it holds even if the GitHub account is taken over. The owner chose releases without a step by hand (OD4) |

## Containment

**Nothing changes for an app in the cloud**: no new way in or out of a container there, so the
layers in the main README and `isolation.nix` stay as they are. No app at home shares anything
with the VM.

At home there are fewer layers, and OD1 is whether that is enough:

1. An ordinary container: no root (an image that wants to be root runs as user 10001, *added 2027-01-02, with HC3*), no capabilities, Docker's filter for system calls, a read-only
   system, and limits for memory, processor and processes.
2. The firewall rule on the computer (D6). **It doesn't hold against someone who gets root there.**

| Attempt | What stops it | Shown by |
|---|---|---|
| An app or a build step reaches the home network, the computer or another app | The rule. For apps, only as far as the owner left it closed (D15) | HC3 tests, with an ordinary container that reaches the same |
| An app runs before the rule is there, after a reboot | D7 | HC3 test |
| A build breaks out of its step | It is an ordinary user's process, without a right to the computer's disk or Docker. The kernel's flaws remain: user namespaces give it more of the kernel to attack than an app has | HC3 tests |
| A build that was taken over, by a bad package for example, leaves something in the cache for later builds, also of the person's other apps | **Nothing** (D17). It stays among the apps of that computer. Emptying the cache and deploying again removes it | HC3 test for the emptying |
| An app breaks out through a flaw in the kernel | **Nothing** (OD1). It is then on the computer | – |
| Someone takes over a creator's account or agent | They can run code in a container on that computer, **as they can in the cloud today**. They can't change its limits (D4) or the rule (D15), but they reach what the owner opened in it | HC3 tests |
| Someone takes over the publisher | The same, on every connected computer. They can't change how apps are confined (D3) or install a program (D13). They also see what is typed as a secret from then on, as in [R12](12-durable-secrets.md#containment) | HC3 tests |
| Someone takes over the relay | They see and can change visits, as the proxy could. They can't give orders (D9) | HC2 test |
| A computer lies about apps that aren't on it | The publisher accepts from a computer only what concerns the apps placed there, and the relay sends it only their visits | HC1 and HC2 tests |
| A creator changes the program on their own computer | They get what an author has already: what visitors send to their own apps. The proxy removes the login's cookies before a visit goes on, as it does for the VM | `canary-probe`, run against an app at home too |
| A computer sends or takes more than its share | The relay limits connections, requests and speed for each computer | HC2 tests |
| Someone finds a code for connecting | It works once, for 10 minutes, and the console shows the new computer's name before it may do anything | HC2 test |
| Someone gets into the GitHub account, or a bad change is merged | **Nothing** (OD4). They can release a program, and every computer that updates itself installs it, with the rights of root. It is the same account that deploys the VM today, but this reaches into homes. The page for connecting a computer says so | – |
| Someone changes a file on its way, or has taken over the platform | The signature (D13) | HC5 tests |
| A visitor attacks a shared app on a computer whose rule is open | **Nothing** but the app itself: through it they reach what the owner opened. The console says so beside sharing | – |
| An app uses the home's connection for something bad | **Nothing stops it** on the ports that are open. It is the creator's own app, and the page says so | – |

## Design

```mermaid
flowchart LR
  A[Agent] -->|MCP| P[Publisher]
  V[Visitor] --> X[Proxy: login and access]
  P -->|orders, encrypted to the end| R[Relay]
  X -->|visits| R
  subgraph home [The creator's computer]
    H[Home worker] --> B[Builder, rootless]
    H --> C[Apps]
  end
  H -->|opens the connection, port 443| R
```

**A deployment** goes as in the cloud. The publisher sends the source, and before it the sealed
secrets. The home worker builds the image, stops the old version, copies the app's data and
starts the new one. If that doesn't answer, the old version and its data come back.

**What replaces what the VM has:**

| In the VM | At home | What is lost |
|---|---|---|
| gVisor | An ordinary container | The layer that keeps an app from the kernel |
| A network policy outside the VM | Nothing | A rule that holds against root |
| A hard limit for each app's disk | The home worker measures each minute, and stops an app that is over. It refuses deployments below 2 GB of free disk | An app can fill the disk within a minute |
| Limits for each person | One total, set on the computer | Nothing |
| Caddy | The home worker passes on visits itself, 100 at a time for each app | Nothing |
| Security alarms | None | Nobody is told of a break-in |
| Output through `runsc-output` | Docker's own log, limited in size | The count of lines left out |

### Where an app runs

The publisher's database gets a table of computers, with their owner, name, keys, when they were
last there and whether they are cut off. `apps` gets the computer, empty for the cloud. `users`
gets the default and how many computers the person may connect (D16). During an update, the release before would send an app at home to the cloud,
because it doesn't know the new column. So HC1 only makes the publisher respect it, and nothing
can set it until a later release.

Everything that asks "the worker" today asks the one that the app is on:

- **Waiting**: one deployment of each author at a time becomes one for each author and place. So
  does the limit of two under way.
- **Away**: a deployment is refused at once. One that was under way goes on when the computer
  is back, and fails after an hour.
- **Deleting** an app whose computer is away ends its address and access at once. The computer
  removes it, and its data after 14 days, when it is back.
- **Stopping by an operator** holds at once, because the relay no longer passes on visits. The
  container is stopped when the computer is back.
- **Not for home**: alarms, `rebuild-all`, and replacing the cloud's key. Nor an operator's limits, as the
  computer has its own (D4), or the collector of apps' output, as what an app prints at home stays there. `get_logs`
  reads it from the computer.
- **Apps that others share from home** are shown as running if their computer answered in the last two minutes.
  It isn't asked for other people's pages, or a slow one would hold those up.

### The default

The console has a page for the creator's computers. For each: its name, whether it is there, its version,
limits and rule, and which apps it has. Above them is "New apps run on: the cloud / *name* / …". If
the computer that is the default is removed or cut off, the default is the cloud again, and the page says so.

Agents are told to leave out `run_on` unless the person said where to run the app, and to say in the
end where it runs. `create_app` answers, for example: "Created recipes. It will run on the person's
computer attic, the default." `run_on: "cloud"` or the computer's name overrides the
default for that app. Without a computer, an agent reads nothing of this.

*Revised 2027-01-02, with HC4:*

- What agents are told is in `create_app`'s description, and was to be a paragraph of the instructions. Claude
  Code cuts those off after 4,096 characters, and they are almost that long.
- `create_app` is refused too if the computer is away, and not only the deployment. The app would stay
  there (D12), so the agent would upload everything for nothing, and then need another name for the cloud.
- What a computer says about itself is kept each half minute, so the console shows it also while the computer is away.
  It is what the computer claims, and the publisher decides nothing by it.

### The firewall rule

The installer sets it up, and the home worker keeps it there (D7). To change it, the owner of the
computer edits a file there that only root can write:

```toml
[firewall]
enabled = true            # false: apps reach everything that the computer does

[[firewall.allow]]        # one device and port, for one app
app = "print-queue"
to = "192.0.2.10:631"
```

- The home worker reads the file when it starts and when told to. With a mistake in it, the rule
  stays as it was, and the command says what is wrong.
- **It is for apps only.** Build steps stay inside the rule even with `enabled = false`, since they run
  whatever an app's libraries bring along, and need only the internet.
- The home worker tells the publisher whether the rule is on, and how many exceptions each app has,
  but not the addresses. The console shows it on the computer's page and beside sharing. `list_apps`
  says that an app has exceptions.
- No order, tool or page changes it. An agent that runs on the same computer with its owner's rights could.
- An exception holds for the app's name. Deleting the app ends it, so that a later app of
  that name doesn't inherit it.

### Connecting a computer

1. The console shows a command with a code that works once.
2. The command checks the system, Docker, and that a probe can be built by the rootless builder
   and can't reach the home network. Then it asks for the limits.
3. It makes the keys and connects. The console shows the computer, and the creator confirms.
   Before that they are told what OD1 and OD4 say. Both the computer and the console show a number
   made from its key, so that they see it is the same one.

An unconfirmed computer is forgotten after an hour. A key that was connected once is never
taken again, so a computer that was cut off comes back only as a new one.

The creator or an operator can cut a computer off. Its apps then can't be visited, and the relay
refuses its key from then on.

**The connection** (HC2, 2027-01-02) is HTTP/2, over connections that the computer opened, with the relay
as the one who asks. There are two, one for orders and one for visits: what nobody takes fills a connection, so
with a single one, a few stalled visits could hold up the publisher's orders. Each stream in it is used as a connection of its own: one with an order has
TLS inside, for which the publisher and the computer each know the other's key. One with visits has plain
HTTP/1.1, so WebSockets need nothing special. To get in, the computer signs a number that the relay made
up, together with the address it meant to reach and which of the two connections it is.

**Visits.** The access check already answers for each visit. It also says where the app is, and
the proxy sends the visit to the VM or to the relay. If the computer is away, the visitor gets a page that
says so. This needs a change on the private side, and an address there for the relay.

### The builder, measured

2027-01-02, on fresh Debian 13 (Docker 26.1, kernel 6.12) and Ubuntu 26.04 (Docker 29.1, kernel
7.0), with four x86 cores and 4 GB, BuildKit 0.35.2, and the plugin's own templates:

| | Debian | Ubuntu |
|---|---|---|
| Starts with Docker's usual limits | No | No |
| Starts with what is listed below | Yes | Yes |
| A step reaches the home network | No | No |
| An ordinary container there does | Yes | Yes |
| On the computer it runs as | User 1000 | User 1000 |
| Reads the computer's disk. A privileged builder did | No | Not tested |
| `python`, and the app answers | 32 s | 33 s |
| `node`, and the app answers | 45 s | 44 s |
| `go`, with nothing prepared | 74 s | 74 s |
| Preparing Go's libraries, once | 104 s | 111 s |
| `go` after that, and after changes, with kept state | 5 to 13 s | 5 to 7 s |

Ubuntu keeps ordinary users from making user namespaces, which rootless BuildKit needs. It worked
with that restriction left on. What the builder's container gets:

- BuildKit's own image, as it is published, pinned by its digest. *Revised 2027-01-02, with HC3: it was to be an image of
  ours. What we need beside it, a script and the filter, is part of the home worker.*
- Two capabilities, `SETUID` and `SETGID`, and no others. It isn't privileged.
- Docker's filter for system calls plus what starting a container takes: `clone`, `clone3`,
  `unshare`, `setns`, `mount`, `umount`, `umount2`, `pivot_root`, `sethostname`, `setdomainname`,
  `keyctl`, `open_tree`, `move_mount`, `fsopen`, `fsconfig`, `fsmount`, `fspick` and
  `mount_setattr`. Upstream's instructions turn the filter off, which isn't needed.
- An AppArmor profile of our own that allows user namespaces, for this container only.
- `--oci-worker-no-process-sandbox`. A step can then see and end the builder's own processes, so
  each build gets a new container.

**The cache** (D17) is BuildKit's own state, on a Docker volume that only builds get. So a base image is downloaded
once, and `npm install` and `pip install` run again only when the dependencies changed. Each build still gets a new
container, and builds run one at a time, as BuildKit's state can have only one user. BuildKit removes what was
least used when the cache is over 10 GB, or a tenth of the disk if that is less. `apps-home cache clear` empties it, and so does
the home worker when a build can't start with it, after an update for example, or when there is no room for a
deployment otherwise.

**Go's libraries** come compiled in an image of their own, which `FROM golang:1.27-alpine` then means, so the template's
Dockerfile stays as it is. The cache alone doesn't spare Go this work: the template compiles everything in one step,
which runs again after each change. BuildKit gets the image with `--opt context:<name>=oci-layout://…`.
It is made for each release, from a source in this repo and with the Go that is pinned there (D18), and not on
the computer: with 1 GB, the libraries weren't ready after 7 minutes. Without an image that works, builds go on
without it, and take longer. `python` and `node` get no such image, to keep the download small.

The short times for `go` above were measured in this way, with the image made there. `python`, `node` and `go` with
nothing prepared were each built with an empty cache.

**As built**, 2027-01-02, with HC3: from the upload until the app answers, by `cmd/home-worker/try.sh`. Ubuntu is
GitHub's runner, and Debian a virtual machine on a busy computer. Both have four cores.

| | Ubuntu 24.04, x86 | Ubuntu 24.04, ARM | Debian 13, x86 |
|---|---|---|---|
| Docker, kernel | 28.0, 7.0 | 28.0, 7.0 | 26.1, 6.12 |
| `python`, first and after a change | 10 and 13 s | 10 and 13 s | 25 and 18 s |
| `node`, first and after a change | 12 and 14 s | 12 and 14 s | 34 and 22 s |
| `go` without its image, first and after a change | 35 and 35 s | 25 and 24 s | 59 and 59 s |
| `go` with its image, with an empty cache | 11 s | 10 s | 25 s |
| `go` with its image, after a change | 2 s | 2 s | 5 s |

After a change, `python` and `node` mostly wait for the old version to end: Docker gives it 10 seconds, as in the
cloud, and these templates don't end when they are asked to.

**Not tested yet**: a real Raspberry Pi and Raspberry Pi OS, which are for M1, and a build that runs out of memory
or disk.

### Signed releases

**What it is for.** The home worker updates itself on computers that we can't see. So it has to
know that a file came from this repo's release workflow, wherever it was downloaded from.

**Who signs.** GitHub's own signature (an artifact attestation): during the workflow's run, GitHub
confirms which repo, workflow, and commit built a file. There is no key of ours that could leak or
be lost. The home worker is compiled with what it accepts: this repo, and the release workflow's file on
`main`. Not a tag: releases run from `main`, and a tag could point to a commit that was never merged. The
version is in the signed list.

**A release** is made by `.github/workflows/release-home.yml` (*HC5, 2027-01-02*). A `feat` or `fix` that changes what
is in the home worker makes one after the merge, when its tests have passed, `home.nix` included. Renovate's updates of
Go, BuildKit and the base images are a `fix` too (D18), as they are for the publisher's image. The workflow:

1. builds the programs and Go's image, both for x86 and ARM. BuildKit's image is pinned in the program. One pinned image
   of Go, in `cmd/home-worker/Dockerfile`, compiles the programs and is Go's image,
2. writes a list with the version and the SHA-256 of each file. The firewall rule is part of the program,
3. has GitHub sign the list, checks that with the program that will check it on people's computers, and publishes
   the release as `home-worker/vX.Y.Z`.

**An update**, which systemd starts a few times a day:

1. The updater asks GitHub which version is the newest. It downloads the list and its signature, and then what
   it needs of the rest for its kind of processor. Go's image is 150 MB, and downloaded only if it changed.
2. It checks the signature and who it names, then each file against the list. It refuses a version
   that isn't higher than its own, so an old release with a known flaw can't be put back.
3. It looks at what the version that runs can do: whether it is connected, and builds a probe. It waits until no app is
   being built, for an hour at most.
4. It starts the new version and keeps the old one. If within five minutes the new one isn't connected, or then can't
   build a probe, the old one returns, and that version is tried again after a day. Otherwise the old one is deleted. Apps
   are Docker's, and keep running meanwhile.

If the computer's owner turned updates off, with `[updates]` in the file there, the console shows that one is
waiting. Until they run `apps-home update`, their apps are compiled with the old Go, and the page says so.

**The first installation** has nothing to check with, so it rests on HTTPS and on GitHub. A small script,
`install.sh`, gets the newest program, which does the rest. `apps-home uninstall` takes all away but apps' data.

**What HC5 settled**, 2027-01-02:

- **The newest version is asked of GitHub**, and was to be asked of the platform. So an update can mend a home worker that
  can't connect any more. The answer isn't signed: whoever changes it on the way can hide a version, but not install one.
- **Each version has a directory of its own**, with its programs, systemd's units and Go's image. Two links say which one
  runs and which one has shown that it works. To go back is to change a link, and it needs no download. If the power is cut
  during a trial, the version that has shown that it works decides after the restart.
- **The updater is not the home worker that runs**, which can't write to where programs are. It is the same program, started
  by systemd on its own.
- **A new version needs to be no worse than the one before**, and not to be perfect: if the platform is away or the computer
  can't build, no update is to blame, and one may be what mends it. The doc said only that it has to connect and build.
- **What one version keeps, the one before must be able to read**, or going back loses it. It is for each change to see to.
- **The signature is checked by a small program beside it**, `apps-home-verify`, with Sigstore's own library. The home
  worker stays without libraries. It adds 7 MB to the download and 19 MB on the disk.
- **A computer that was off for years** gets today's roots: each set of them is signed by the one before, and the program
  has one. Tried with a set that had run out in April 2023. It needs the clock to be right, which a Raspberry Pi
  gets from the network.
- **The workflow accepts no other trigger than a push to `main`, and its file's name can't change**: installed programs know it.
  They also know the repo's number at GitHub, which nobody gets who takes over its name.

**What it doesn't do**: it shows where a file was built, not that it is free of flaws, or that the
owner approved it. Whoever can release from this repo can install on every connected computer.

## Milestones

| | What works then | Chunks |
|---|---|---|
| **M1: the owner's own computer** | The owner's agent publishes to the owner's Raspberry Pi 5 by default, and friends can visit the app. Installed and updated by hand | HC1 to HC4 |
| **M2: a friend's computer** | A creator connects a computer without help, and it stays up to date. An old Raspberry Pi works too | HC5, HC6 |

Nobody but the owner can connect a computer before M2.

## Chunks

| Chunk | What | Done when |
|---|---|---|
| **HC1** | The publisher knows several places to run, also several of one person's | Tests with two workers: each app's orders go to its own. With one away, the other's apps are deployed, deleted and listed as before, also for the same author. A deployment to the one that is away is refused at once, and one under way ends after the time. What a worker says about an app that isn't on it is left out: state, usage, logs and secrets. The release before works with the new tables. Nothing can place an app at home yet, and production behaves as before |
| **HC2** | The relay, and connecting a computer | Tests: a computer that refuses every connection is connected with a code and takes orders and visits, WebSockets too. A used or old code is refused. A computer that was cut off is refused at once and after a restart of the relay. The relay can't give an order of its own. A computer gets no visit for an app that is elsewhere. Limits hold for one computer while another isn't slowed. Visitors get a page when it is away |
| **HC3** | The home worker, for x86 and ARM | In a booted VM with ordinary Docker, `nixos/tests/home.nix`: all templates are published, rolled back, stopped and deleted, and a version that doesn't start gives back the old one with its data. **Each of these is refused while an ordinary container does it**: reaching a device at home, the computer by each of its addresses, and another app, from an app and from a build step. Apps wait for the rule after a reboot, and stop if it is taken away. The second build of an app uses the cache, another app's build uses the same base image from it, and after emptying nothing is left of either. The cache stays below its limit. An app can't reach the cache, only builds can. A cache that is broken is emptied, and the build works. Without Go's image a build works too. With it, the Go template is built from its sources within 15 s, [R17's goal](17-faster-builds.md#what-done-means), and the second builds of `python` and `node` are timed, by hand on x86 with 4 cores. A builder that can't be rootless stops the installation. An order with a field too many is refused. **The file (D15)**: an exception lets that app reach that device and port, and not another app, another port or a build step. With the rule off apps reach the device and build steps don't. A mistake in the file changes nothing, and no order changes the rule. The user's other containers keep running and keep their network. The builder is also tried on GitHub's Ubuntu runner, which has the restriction on namespaces |
| **HC4** | The default, `run_on` and the console | Tests: without a computer, agents see nothing new. With one as default, `create_app` places the app there and says so. `run_on` overrides it, and another person's computer is refused as if it didn't exist. An agent can't change the default. Removing the computer makes the default the cloud. Nobody connects more computers than an operator set. The console shows away and since when, and an open rule also beside sharing. **M1**: on a real Raspberry Pi 5, HC3's refusals hold, and the owner publishes an app that a friend opens |
| **HC5** | Signed releases, the installer and updates | Tests: each of these is refused while the same file, rightly signed, is installed: no signature, one from another repo, from another workflow or branch of this one, a changed file, and an older version. A new version that doesn't connect is replaced by the old one, with its images and rule, and with apps running all the time. A changed image is refused too, and a release whose builder can't build a probe is replaced by the old one. Renovate's update of the pinned Go makes a release that is installed. With updates off nothing is installed. Installing and removing leave the rest of the computer as it was |
| **HC6** | Small computers, and a friend | On the owner's older Raspberry Pi: HC3's refusals, the times and memory of each template's build, first and later ones, and a week in use. The smallest computer is settled (OD7), and the installer refuses smaller ones. **M2**: a creator connects a computer from the page alone |

HC1 comes first and is useful by itself. HC2 and HC3 can be built side by side after it.

## Out of scope

- **Moving an app** between the cloud and a computer. Its data has to be copied and its secrets entered
  again. Until then, publish it under a new name.
- **Mac and Windows** (D14).
- **A graphics card** for apps.
- **Apps that run on two computers** at once.
- **Backups** of data at home. `download_data` works as it does for any app.
