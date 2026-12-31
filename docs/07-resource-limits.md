# R7 — Resource limits that isolate apps

**Scope**: what one app, one person's apps together, or one build may use of what they all share: memory,
CPU, processes, disk, network and the platform's own services. How that is
enforced and tested, what happens at each limit, and who gets to know. No change
to what an app may reach.

**Builds on**: the layers in the main [`README.md`](../README.md), and the limits
that `start` and `buildArgs` in `internal/worker` set. Chunk prefix `RL`.

This doc says which limits to have. It doesn't compare them with what is
enforced today: that is in the code, and [`SECURITY.md`](../SECURITY.md) says
where a gap is reported.

## Why

One person's app must not decide whether another person's works. Most trouble
won't be an attack but a loop that never ends, a log that grows, or a query that
reads everything, in code that an agent wrote and nobody read.

A limit per app isn't enough for that. It answers "how much may this app use",
but not "what is left for the others when several apps use all they may". And
every app has the same limits, which were guesses.

### What was measured (2026-12-30)

From the running VM's metrics, read only, over its first day:

| | Seen |
|---|---|
| Apps | 2 to 4 at a time |
| CPU, quiet night with 2 apps | 0.2 cores for the whole VM |
| CPU, 95th percentile, with builds and deploys | 2 cores |
| Memory, at the highest | 1.7 GB for everything: system, builds and apps |

So nobody is near a limit yet, and these numbers can't say whether the limits are
right: they are the VM's, not an app's. Nothing measures one app (`RL2`).
*(Added 2026-12-31: now something does. Each app's use is collected since the
evening of 2026-12-30.)*

In a throwaway VM with this repo's own modules, on a shared machine:

| Question | Found |
|---|---|
| What does an idle app take? | 27 MB and 31 threads, for a small Go program: mostly gVisor itself |
| Does a slice around a container limit it? | Yes. Memory, CPU, threads and disk speed were set on the slice first, and the container started inside it. A program writing without pause was held to about the 5 MB/s it was given |
| Can a limit change while the app runs? | Yes, with no restart: memory, CPU and threads on the container, disk speed on the slice |
| Are deaths still counted afterwards? | On the slice, yes, also with the container gone. Docker's flag for it was already back to "no" after a restart |
| Can the kernel tell a large sandbox from a small one? | No. One with 42 MB and one with 299 MB got the same score |

How much one app slows another was **not** measured. The machine was busy, and
its delays changed more by themselves than a limit would change them. `RL1` does
that, and each number marked "`RL1`" below waits for it.

On GitHub's runners, by `nixos/tests/limits.nix` (4 CPUs, 4 GB). The numbers are
the quiet app's 95th percentile in ms:

| Beside it | Alone | With the limit | Without it |
|---|---|---|---|
| Five apps of one person, 4 busy threads each | 28 | 58 | 1846 |
| Writing large files, held to 10 MB/s | 17 | 17 | 139 |
| 8 at a time writing and syncing small files, held to 200 a second | 17 | 19 | 30 |
| Reading more than fits in memory, held to 20 MB/s | 17 | 17 | 27 |

- D3 works: an app that went from below its promise to its limit as fast as it could,
  beside others that kept to theirs, was the one ended, each time. The system's
  services and a running build went on.
- With a disk speed that low, the shared journal costs the quiet app little, so D6
  stays as it is. The real disks are faster than these caps, which `RL2`'s metrics
  correct.
- *(Added 2026-12-31.)* The CPU is where the first goal is closest: in the last
  run the quiet app was 2.5 to 2.8 times slower beside the five busy ones, and 3
  is allowed. The runners differ, so look at that number before blaming a change.
- An idle app takes 18 MB, so D4's promise of 128 MB leaves room to work.

## What "done" means

"Quiet" is an app that answers a small request, does a little work for another
and writes a small file with `fsync` for a third. It belongs to another person than
the loud app.

| Goal | Verified by |
|---|---|
| While another app uses all it can of any one resource in [the table](#the-limits), the quiet app's 95th percentile stays within three times what it was alone, and no request fails | `RL1`'s test, one case for each resource |
| Each of those cases shows that the load would hurt | The same case with that one limit taken away: the quiet app must get worse, or the test fails |
| All apps at their limits at once stop neither the system's services nor a build | `RL3` test |
| A build at its limits doesn't stop or slow an app beyond the first goal | `RL3` and `RL4` tests |
| One app's disk use never makes another app's deploy fail | `RL4` test |
| One person's five apps at full speed leave the first goal standing for another person's one app | `RL3` test for memory and CPU |
| A creator's agent can say, without the operator, which limit an app hit and when | `RL2` test through the MCP tools |
| A creator sees in the console how close each app is to its limits, how that changed, and when it hit one | `RL8` tests |
| The operator can change one app's limits without a deploy, and it lasts through deploys, rollbacks and `rebuild-all` | `RL6` test |

## Questions for the owner

Answered 2026-12-30. The owner decided OD1, OD4, OD5 and OD7. OD2, OD3 and OD6 were
put to them as what happens unless they object, and they didn't.

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | May the limits of all apps together exceed what the VM has? | **Yes, but not what is promised.** Each app is promised a small share, and the promises must fit. The rest is first come, first served, under a ceiling that protects the system (D1, D4). If all limits had to fit, a handful of idle apps would fill the VM. The price: when many apps are busy at once, one that uses more than its promise can be restarted although it is under its own limit. | Yes |
| OD2 | Do the defaults change now: 512 MB of memory, one core, 1 GB of data? | **No.** Nothing measured speaks against them. `RL1` and a month of `RL2`'s numbers decide. | As recommended. *(Added 2026-12-31: `RL1` gave no reason to change them. The month is over at the end of January 2027.)* |
| OD3 | Who changes one app's limits? | **Only the operator**, with a command, up to the worker's maximum. The creator and their agent see the limits and the use, and ask. If creators could raise them, the promise in OD1 would be theirs to spend. | As recommended |
| OD4 | Is an app stopped if it keeps running into a limit? | **Yes: after ten deaths within an hour it stays down** until its creator deploys, rolls back or starts it. Starting is the most expensive thing an app does, and an app that dies every few minutes helps nobody. Visitors get a page that says so. *(Added 2026-12-30: deaths because the whole server ran out of memory aren't counted, since they aren't the app's mistake.)* | Yes, stop it |
| OD5 | May `RL1` use a throwaway VM as large as the real one, on the same kind of disk, for an afternoon? | **Yes.** GitHub's runners can show that a limit works, but not how fast our disk is, and the disk limits need that number. It takes a change on the private side, which is undone afterwards. | **No.** Only the tests in CI |
| OD6 | Does this wait for R8's answer? | **No.** [What carries over](#if-r8-moves-apps-into-vms-of-their-own) is most of it, and the rest is small. | As recommended |
| OD7 | Do a person's apps also share limits? | **Yes, for memory, CPU and disk space.** With limits for each app only, whoever has five apps gets five times what someone with one gets. Suggested: 1.5 GB of memory and 15 GB of disk. | **Yes, with 2 GB of memory and 30 GB of disk.** If the disks get tight, they are made larger |

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Three groups share the VM: the system, the builds and the apps.** Each is a systemd slice. Builds and apps have a hard memory ceiling. What is left when both are full is the system's: Docker, the worker, Caddy, SSH and the exporters. | A limit on each app adds up to more than there is (OD1), so something must hold for all of them together. With a ceiling on the group, the kernel looks for something to end inside the group, never outside it. |
| D2 | **Each app has a slice of its own inside the apps' group, and its limits are set there before its container starts.** Docker puts the container in it (`CgroupParent`). Its name is made of the person's number (D16) and the app's (its quota project), because systemd reads each `-` in a name as a level. Docker still gets the same memory, CPU and process limits, as the inner of two walls. | The slice outlives the container, so its counters survive a restart, and a limit can change without one. All of them are set in one way. |
| D3 | **When the apps' group is nearly full, the worker ends the app furthest above its promise.** The group gets a `memory.high` somewhat below its ceiling. From there on the kernel slows down whatever allocates more and wakes the worker, which reads each app's use at that moment and chooses: of the person whose apps are furthest above their promises together, the app furthest above its own. A person's group works the same way, and there only their own apps are candidates. *(Revised 2026-12-30: the worker isn't woken but looks ten times a second, which costs next to nothing and has no event to miss. The kernel's slowing down still gives it the time. The mark is an eighth below the ceiling, at most 512 MB. For a person it is their limit, with the ceiling an eighth above it, at most 256 MB. Memory that only caches files doesn't count: the kernel takes it back by itself.)* *(Added 2026-12-31: what a group's memory is made of can be missing from the kernel's numbers for up to two seconds, and is zero for a new one. An app that wrote a file right after a deployment was ended for it. So nobody is ended while more than an eighth isn't counted, and the ceiling holds meanwhile.)* The ceiling stays behind it: if an app still gets there first, the kernel chooses, by the `oom_score_adj` that the worker keeps in step with each app's use. | gVisor keeps an app's memory in a memory file, which isn't counted as its process's own, so the kernel can't see by itself which sandbox is the largest. A score that is set every few seconds is too old for an app that fills its limit between two rounds, so the choice is made when it is needed. None of this was tried: `RL3` must show it, and sets the distance between the two marks. *(Added 2026-12-31: it was shown, see [what was measured](#what-was-measured-2026-12-30).)* |
| D4 | **An app is promised 128 MB of memory, and a new app is refused when the promises no longer fit under the apps' `memory.high` (D3).** The promise is also the app's `memory.low`: when memory is short, the kernel takes it from others first. A person's group has the sum of its apps' promises, or theirs wouldn't count. The refusal says that the server is full, and the operator is told. | It says how many apps fit, before they are deployed and not when they are busy. |
| D5 | **CPU is shared by weight and capped by quota.** The system's weight is the highest, then the apps', then the builds'. All persons have the same, and so do all apps of one person. | The weight decides when the CPU is short, and costs nothing when it isn't. The quota stays as well, so that an app feels the same on a quiet day as on a busy one, and its author isn't surprised later. |
| D6 | **Disk speed is capped per app, in bytes and in operations per second, on each of the two disks**: the one with apps' data and the one with their images. Both are `io.max` on its slice, with a number for each disk. Builds get their own caps on theirs. | The kernel counts delayed writes against the group that made them, on both XFS and ext4. *(Added 2026-12-30: to begin with, an app may write 40 MB and read 100 MB a second, with 300 and 1,000 operations.)* A weight would be fairer, but works only with a certain I/O scheduler or cost model set up for the disk, and nothing would tell us that it had stopped working. |
| D7 | **Disk space is counted with everything an app causes**: its data, the copies made before deploys, and its images. Copies: three, but together at most twice the app's data limit. Images: three versions, but together at most 3 GB. The oldest go first, and never the newest copy or the running version. The check for room asks for this app's share, not only how full the disk is. *(Revised 2026-12-31: the disk is mounted with `allocsize=64k`. By itself XFS sets aside more and more for a file that grows and counts it as the app's, so a file of 900 MB could look like a full 1024.)* | What an app costs is all of that, and its creator should see one number for it. |
| D8 | **The network is limited where the firewall already stands, by the app's own bridge**: bytes per second each way, and open connections to the outside. | One place knows which app a packet belongs to, and an app can't change it. Dropping what is over the rate is enough: TCP slows down. *(Added 2026-12-30: the limits are in a table of their own beside the firewall's. A reload replaces the firewall's table, and the kernel would forget which connections it had counted. New connections are limited too, to 100 a second after the first 500: a closed one stays in the kernel's table for a while, and `ct count` doesn't count it, so the table couldn't be sized by open ones alone.)* |
| D9 | **Caddy allows each app a number of requests at a time** (`max_requests` of the upstream), and answers 503 above it. | Caddy is shared, so what waits for a slow app must not add up there. *(Checked 2026-12-30 in the source of the pinned version, 2.11, and by trying: it needs no health checks, and Caddy's error is a 503, where an app that can't be reached is a 502 or 504, so the two get different pages. WebSockets and server-sent events count until they end, and a new config doesn't lose the count. Caddy has no counter for it, so it writes one line for each request it turned away, with the app's host name and nothing about the visitor, and the worker counts those. Added on the same day: it takes at most 16 KB of response headers for each.)* *(Revised 2026-12-30: 100 requests instead of 200. Caddy keeps an answer's headers until the answer is over, about 1.1 MB for 16 KB of short ones, and one person's five apps at both limits must fit into its memory, which is now 1.5 GB. WebSockets and event streams count towards the 100 for as long as they are open, so an app that keeps one for each open page has room for 100 pages.)* *(Revised 2026-12-31: a few more than the limit can get in. Caddy looks for room first and counts then, so requests that arrive at the same moment may take one last place together, at most about one for each of its threads.)* |
| D10 | **An app's output has a budget**, like the rest of what it uses. | Whatever an app prints is work for services that all apps share. *(Decided 2026-12-30 after measuring, see [Output](#output): Docker's own options change what is kept, not what Docker reads.)* A process for each container stands between the sandbox and Docker, reads at most 256 KB a second, and passes on 50 lines a second after the first 3000. |
| D11 | **Builds take turns by author.** The publisher sends the worker at most one deployment per author at a time. The others stay queued in its record, and `get_deployment` says how many are ahead. | One build runs at a time, and may take ten minutes. A person can have two deployments under way, and turns decide whose is next. Only the publisher knows people. |
| D12 | **Limits belong to the app, not to its version.** The publisher's record holds what the operator set, and the worker applies it to the running container at once. | Today they are stored with each version, so a rollback would bring old ones back. The record is what `rebuild-all` works from. |
| D13 | **A lowered limit never destroys anything.** A memory limit below what the app uses now is refused, with the number. A data limit below the use is allowed: the app can read and delete, and not write more. | Setting the first would end the app on the spot. |
| D14 | **All limits are in one table in the worker's config**, as numbers with the resource's name, without Docker's words for them. | One place to read, and R8 can replace what is underneath. |
| D15 | **The operator hears once in 24 hours that an app is hitting its limits**, as an event of its own beside `limit.reached`, which is about what a person may do. Creators aren't notified: they or their agent see it when they look. | An app in a loop must not become a stream of messages. |
| D16 | **A person's apps share a group: 2 GB of memory, an equal part of the CPU when it is short, and 30 GB of disk.** The group is a slice between the apps' and each app's. The publisher gives every person a number and tells the worker the number of each app's owner, never a name. An app whose owner the worker wasn't told is in a group of its own. The limits for each app stay. | OD7. What is shared fairly is shared between people, not apps. A person's apps can get in each other's way, which their owner can do something about. The VM needs to know which apps belong together, not to whom. |
| D17 | **A person's disk space is what D7 counts, for all their apps, and deleted ones until their data is gone from the trash.** *(Revised 2026-12-30: a deleted app counts with its data only, and with a copy that an unfinished undo still needs. The worker now removes the other copies soon after the deletion.)* It is checked before a deploy. If the new version doesn't fit, the deploy is refused, and the message lists the largest apps. A running app isn't stopped by it: its own quota holds. | Deleting and starting again must not get around the limit. With the defaults, five apps can't use more than 30 GB in all, so what it stops is exceptions and the trash. |
| D18 | **Creators get a `start_app` tool** for an app that was stopped after ten deaths (OD4). It starts the same version and begins a new count. It refuses an app that the operator stopped: the two are told apart in the record and in every message. | A deploy or a rollback also brings the app back, but neither fits when the cause was outside the app, such as a service it calls. |
| D19 | **The console shows an app's creator its use beside its limits, now and over time** (added 2026-12-30, at the owner's request). The publisher keeps the history: for each app one point every 10 minutes, with the highest and the average, for 30 days. | A number says that an app is near its limit, a line says whether it is getting there or was there once. The VM keeps an hour only, and what it says is a claim that the publisher checks anyway. |
| D20 | **The charts are SVG that the publisher draws in the page**, without scripts. | The console's content policy allows no scripts, and R4 can restyle the charts or replace them. The history and its limits stay. |

## Considered and rejected

| Idea | Why not |
|---|---|
| Sum of all limits must fit in the VM | See OD1. Most apps are idle most of the time. |
| `mode=non-blocking`, or another of Docker's log drivers, for the output | They change what is kept, not what Docker reads. See [Output](#output). |
| Docker's logging plugin for the output | It gets lines from Docker, which has read them already, and an app would hang while the plugin restarts. |
| Swap, or compressed memory | Trades one app's death for everybody's delay, which is what this is meant to prevent. |
| Limits through Docker's options alone | Their counters end with the container, and not every option works with gVisor. |
| Choosing whom to end by a regular look only, as `systemd-oomd` does | An app can fill the rest between two looks. D3 has the kernel slow it down and call. |
| A core of its own for each app (`cpuset`) | As many apps as cores. |
| Limits inside the app, with `ulimit` or gVisor's own settings | They are part of what we don't trust. They can come on top, never instead. |
| `memory.high` for each app, as its limit | An app held back by the kernel looks hung, and its author has nothing to go by. A restart with a reason is easier to understand. *(Revised 2026-12-30: each app has it after all, but isn't left there. At its limit the worker ends it, as in D3, and the kernel's own ceiling is an eighth higher, at least 32 MB. A test showed why: with a disk speed (D6), what an app has written and the disk hasn't taken yet stays in its memory, and the kernel ended an app that only wrote a large file. Now it waits.)* |
| Taking limits from the Dockerfile, a file in the source or a tool's argument | The code would choose its own limits. |
| Disk speed, network, connections and requests for each person as well | The limits for each app are simpler and may well be enough. Reopen this if `RL2`'s numbers say that one person's apps together slow others down. |
| Stopping apps nobody uses, and starting them on a visit | Saves memory, but it is another project, and belongs to R8's comparison: start time is one of its questions. |

## Containment

Nothing here opens a way in or out. Every limit is set by the worker or the VM,
outside the sandbox, so an app that takes over its own gVisor still has them.

| A hostile app could try | What stops it | Shown by |
|---|---|---|
| To use up what the others need | The limits below, in the VM (layers 1 to 3 in the README) | `nixos/tests/limits.nix`, one case each with its control |
| To choose or raise its limits | They come from the publisher's record, and the worker checks them against its maximum. Nothing in the image or the source is read for them | `worker.nix`: a source that asks for more gets the default |
| To count as someone else's app, or get around the limits with many apps | The number comes from the publisher's record of who owns what, and the group is made outside the sandbox | `RL2` test: apps of two persons are in two groups. `RL3` test: five apps of one person |
| To get another app ended when the group's memory is full | D3: the worker chooses one above its promise, and there is one whenever the group is full, because the promises fit together. **Not guaranteed** if the group's ceiling is reached before the worker has acted: then the kernel goes by the last scores, and may end an app within its promise. It starts again with its data | `RL3` test |
| To hide what it used, or blame another app | Counters come from the VM's kernel, one set for each app's slice, and not from the app or its output | `RL2` test: an app that prints a false message about a limit |
| To mislead an agent through the report | Numbers and the worker's own fixed sentences only. What the app printed stays marked as untrusted text | `RL2` publisher test |
| To fill the operator's metrics | A fixed number of series for each app, whatever it does | `RL2` test |
| To put something into its creator's page, or the page of another | Charts are drawn from checked numbers, and messages are the worker's fixed sentences, escaped like all else. The page asks the record who owns the app | `RL8` test: a worker that answers with markup, absurd numbers and another person's app |

A VM that someone has taken over can lie about all of this, as it can about logs.
The publisher cuts and cleans the report like every other answer.

## Design

### The limits

"In gVisor" says why the limit holds for a sandbox. For the first four it is the
same reason: gVisor's own threads, its file server and the app's memory are all in
the container's cgroup
([resource model](https://gvisor.dev/docs/architecture_guide/resources/)), so
the VM's kernel counts them and the sandbox has no say. That was checked in the
source of the release that `flake.lock` pins, and in a VM.

| Resource | Limit for each app | For all | Set by | In gVisor |
|---|---|---|---|---|
| Memory | 512 MB, no swap. `/tmp` (64 MB) counts | 2 GB for each person, D16. Ceilings, D1 | `memory.max` | Holds. App memory counts as `shmem`, so read the total, not `anon` |
| CPU | 1 core | Weights, D5 | `cpu.max`, `cpu.weight` | Holds. The app sees two CPUs at least, whatever the quota, and as many as it had when it started: more than two are of use only after a restart |
| Processes and threads | 256 in the VM's kernel | The kernel's own maximum is far above the sum | `pids.max` | Holds, but counts gVisor's threads, not the app's processes one to one |
| Disk speed | Bytes and operations per second, for each of the two disks: a cautious number first, then from `RL2`'s metrics | The sum may exceed the disk | `io.max` | Holds for data, which gVisor writes from inside the cgroup. The journal of the file system is shared: `RL1` measures what is left |
| Files on disk | 1 GB and 10,000 files plus 100 per MB | D7, and 10 % of the disk kept free | XFS project quota | Holds: the VM's file system refuses the write |
| Data, copies and images together | D7 | 30 GB for each person, D17 | The worker, before each deploy | Not involved |
| Network speed | 100 Mbit/s each way, `RL1` | What is outside the VM decides | nftables, on the app's bridge | Holds: outside the sandbox. Everything the sandbox sends crosses the bridge |
| Outgoing connections | 512 open at a time, and 100 new ones a second | The kernel's table is sized for all apps at their limit | nftables `ct count` | As above. gVisor's stack keeps the connections, and the VM's kernel tracks each one it lets out |
| Requests at a time | 100, each with at most 16 KB of response headers | Caddy has 1.5 GB of memory | Caddy, D9 | Not involved |
| Output | 50 lines a second and 3000 at once, where each 256 bytes count as one more. 256 KB a second is read | | `cmd/runsc-output`, D10 | Not involved: it leaves through a pipe |
| A build | 4 GB of memory, 4 cores, 8 GB of disk, 10 minutes, an image of 1.5 GB | One at a time, D11 | As for an app | As for an app: BuildKit runs inside one sandbox |

*(Added 2026-12-30.)* 100 Mbit/s, 512 connections, 100 new ones a second, 100
requests and the budget for output are chosen, not measured. The kernel's table for
connections has room for 200 apps (the worker's ports) with 512 open, 500 opened
at once and 1,000 closed in the last 10 seconds each, which is a calculation.
What holds was measured on GitHub's runners on the same day:

| | With the limit | Without it |
|---|---|---|
| An app sends, and receives | 12.8 and 12.7 MB/s | |
| The quiet app's 95th percentile beside an app that sends (16 ms alone) | 31 ms | 319 ms |
| Connections that an app has open when it tries 1500 | 512 | 1500 |
| The quiet app's 95th percentile beside those (16 ms alone) | 18 ms | 16 ms |
| The quiet app beside 1000 requests that stay (16 ms alone) | 16 ms | No answer |

The numbers without "`RL1`" are today's or a first proposal, and `RL1` may change
them too.

### Room for all

The VM's size is the private side's to choose. This side works out the ceilings
when the VM boots, from the memory it finds:

- builds: 4 GB, one build at its limit,
- the system: 2.5 GB. *(Raised from 2 GB on 2026-12-30: Caddy may use 1.5 GB of it
  instead of 1, and the others keep the 1 GB that was left for them. The apps' part
  is 0.5 GB smaller for that, which is what four apps are promised. The tests' VMs
  have 4 GB and set 1 GB here, as before, so their apps' part is the same.)*
- the apps: the rest.

If the apps' part is less than eight promises, the worker logs an error and
deploys nothing new, but starts what it has.

### What happens at a limit

| Limit | The app | Its visitors | What the report says |
|---|---|---|---|
| Memory | Ended as a whole and started again. `/tmp` is empty, `/data` stays | A 503 page for a few seconds | "Ran out of memory (512 MB)", with the time |
| The apps' ceiling | The same, for an app above its promise | The same | "The server ran out of memory while this app used more than its promised share", which is not its author's mistake |
| The person's memory | The same, for the app of that person furthest above its promise | The same | "Your apps together ran out of memory (2048 MB), and this one was ended", with what each used |
| CPU | Slows down | Wait | Share of the last hour in which it was held back |
| Processes | gVisor ends when it is refused a thread, and the app starts again | A 503 page for a few seconds | "Too many processes or threads (256)" |
| Disk speed, network speed | Slows down | Wait | Share of the last hour spent waiting for the disk; bytes sent and received |
| Files on disk | Writing fails with "No space left on device". It keeps running, and can delete | Whatever the app makes of it | "/data is full (1024 MB)", and a warning from 80 % |
| The person's disk space | Keeps running. The next deploy is refused | Nothing | "Your apps use 29 of 30 GB", with the largest, and a warning from 80 % |
| Outgoing connections | New ones fail, open ones stay | Whatever the app makes of it | "Too many open connections (512)" |
| Requests at a time | Doesn't notice | 503 above the limit | How many were turned away |
| Output | Keeps running. Lines over the budget are left out, and beyond 256 KB a second printing waits | Nothing | How many lines were left out |
| Ten deaths in an hour (OD4) | Stays down | A page that says that its author has to look at it | "Stopped after ten crashes in an hour", with the reasons |
| Build | The build fails, and the old version keeps running | Nothing | The deployment's error names the limit, not only the step that failed |

### How the worker knows

- **Use**: every 15 seconds it reads each app's cgroup and quota. It keeps the
  highest value and the last hour in memory.
- **Deaths**: the slice counts kills and refused processes (`memory.events`,
  `pids.events`), and still has the count when the container is gone. A kill
  without an `oom` of the slice's own came from a group above it, and each group has its own counter.
  Docker's own
  flag doesn't do: it is lost when Docker starts the container again.
- **The rest**: Caddy's, nftables' and the quota's counters, on the same round.
- The last 20 events of an app are kept with its state on disk, so that they
  outlive the worker. *(Added 2026-12-30: an app at its limit of connections,
  requests or output may be there at every look, so what comes within 10 minutes
  of such an event is added to it, unless the app was deployed or started since.)*

### Where it shows

- `list_apps` shows each app's limits, and its use of memory and
  data, and what the person's apps use together.
- `get_logs` and `get_deployment` begin with the events since the last deploy, if
  there are any, outside the block with untrusted text. An agent told "it doesn't
  work" already calls `get_logs` first, so it needs no new tool.
- `instructions.md` gets a short part: what the limits are, what each message
  means, that the person can ask the operator for more, and that an app must
  survive a restart at any time.
- The console shows the same to the app's creator, with charts: see below.
- The operator gets metrics for each app: memory, CPU, held back, I/O, data,
  deaths by reason. At most ten series for each app. **On the private side**,
  the scrape must accept that many, and an alert is wanted when the apps' group
  is above 90 % of its ceiling for ten minutes.

### The console

For the creator of the apps only. Today's console is enough for it, so it doesn't
wait for R4.

- **The list of apps**: at the top, what all the person's apps use of the person's
  memory and disk space, with each app's part. Beside each app, its memory and
  data as a bar with the limit, and a mark if it hit a limit in the last day.
- **An app's page**: a bar for each limit that has a use to show, with both numbers
  in words ("310 of 512 MB"). Below, a chart each for memory, CPU and data, over a
  day or 30 days, with the limit as a line and a mark where the app hit it. Then
  the last events, in the words of the table above.
- A bar changes its look from 80 %, and says so in words too, not by colour alone.
- Only limits that are enforced are shown as limits. No data is a gap in the line,
  never a zero, and the page says how old its newest number is.
- Beside a limit that was hit stands what to do: what usually causes it, and that
  the operator can allow more.

The leading publisher asks the worker for the use of all apps once a minute, in one
request, and writes the points. Numbers that can't be true are left out: below
zero, not a number, from the future, or for an app that the record doesn't know.
Deleting an app deletes its history.

### Output

*(Added 2026-12-30 with `RL5`.)* Docker reads all that a container prints,
whichever log driver it has: `mode=non-blocking` and the `local` driver change what
happens afterwards, and `none` throws it away after reading. That is from the
source of the pinned version. An app that printed 80-byte lines as fast as it could
for 8 seconds cost Docker's service this, on a runner on 2026-12-30:

| | Cores | Written | The quiet app's 95th percentile |
|---|---|---|---|
| Nothing printed | 0.01 | 0 | 12 ms |
| `json-file` | 1.08 | 2.7 MB/s | 19 ms |
| `json-file`, non-blocking | 1.52 | 2.8 MB/s | 25 ms |
| `local` | 1.42 | 0.8 MB/s | 26 ms |
| `local`, non-blocking | 1.68 | 1.5 MB/s | 28 ms |
| `none` | 0.48 | 0 | 16 ms |
| `json-file` behind `runsc-output` | 0.01 | 0.03 MB/s | 12 ms |

So the budget is kept before Docker. With a clock that is slow to read, as a VM may
have, the last one takes 0.04 cores: `runsc-output` reads the clock once for each
piece of up to 64 KB, not for each line.

- **Where**: Docker starts `runsc-output` in place of `runsc`. When a container is
  created it puts a process between the sandbox's stdout and stderr and Docker,
  and becomes `runsc`. The process belongs to the container, so a restart of
  Docker or of the worker loses what it did before, and no more.
- **Which containers**: every one that doesn't say otherwise, so forgetting it
  isn't possible. Only a build says otherwise, with an annotation, which an image
  can't set: it writes its image to stdout, and BuildKit limits what its steps
  print.
- **The budget** counts as the publisher does for the operator's logs, so nothing
  is cut twice.
- **While an app starts** the budget is the same. In the 30 seconds that it has to
  answer, about 7 MB are read. An app that prints more waits for that, and may be
  too late.
- **The count** is in a file for each app that the worker reads.
- **Rights**: it reads what an app wrote, so before it does, it gives up all but its
  open files. Each has a user of its own without capabilities, sees no process, no
  network and an empty directory for a root, can't gain privileges, and can't write
  a file larger than the count.
- **If it can't start**, neither does the container, and Docker says why.
- **Updates**: a container keeps the path of the runtime that it was started with, so
  Docker controls it with the gVisor that it runs on until the worker replaces it.
  That needs a path without `runtimeArgs`: for those Docker writes a script, which
  it deletes when it starts. A fixed link to the newest one would have a new gVisor
  control an old one's sandbox. Nix keeps the runtime for as long as the container
  is there, by a link in the container's own directory.

### Changing one app's limits

```bash
/publisher admin limits <app>                       # shows them, and the use
/publisher admin limits <app> memory=1024 data=5120 # in MB; until changed again
/publisher admin limits <app> default
/publisher admin limits --user <name> memory=4096 disk=61440
```

The record gets a column for each limit, empty for the default, so a new default
reaches every app that has no exception. The worker gets one new request, which
checks the maximum, saves the limits with the app and updates its slice and
container without a restart. The publisher sends the limits with each deploy as
well. Those stored with versions are read until each app has its own. Limits that come with a deploy become the app's when the new version has answered, so a deploy that fails changes nothing. A person's
limits are kept and sent in the same way.

*(Added 2026-12-31.)* Once a minute the worker compares the slices' memory and CPU
limits with what it has saved, and puts back what differs. So a change with
`systemctl` in the VM doesn't last: use the command.

### The test

`nixos/tests/limits.nix` boots the VM's real modules as `worker.nix` does, and
deploys the quiet app and a loud one through the worker. The loud one takes its
orders over HTTP: burn, allocate, fork, write, sync, connect, print, send. Each
case has four steps:

1. the quiet app alone: its times, and that everything answers,
2. the loud app at full speed: the first goal holds, and the limit's own counter
   moved, so the load was really there,
3. **the control**: the same with that limit taken away (a changed
   slice, a deleted rule). The quiet app must fail, or be at least twice as slow
   as in step 2,
4. the limit back.

*(Added 2026-12-31.)* Two cases ask for less in step 3. For CPU, the quiet app must be
1.5 times as slow as in step 2. For disk speed, the loud app must get 1.5 times the
rate that it was held to, and the quiet app's times are only printed. The worker
would put a memory or CPU limit back while the control runs. So for memory, step 3
raises the limit through the worker, and for CPU it pauses the worker meanwhile.

*(Added 2026-12-31.)* `limits.nix` and `network-limits.nix` are several tests each,
which CI runs on a runner each. The largest file is 200 MB instead of 900: that an app
which writes isn't ended depends on how many times its memory the file is, and its
memory is 64 MB here, so it is still three times. The test VMs read their clock as the
real VM does. NixOS's test driver sets a slower one, which made Docker look more
expensive than it is. Only `network-speed` keeps the slower one: with the real VM's
clock, one download through the limit of D8 got anything from 1 to 17 MB/s, where
12.5 are allowed. With the slower one it still got 1.3 to 14, so the case now has eight
downloads at once, and measures for 16 seconds: over 4 seconds an app sent at 12 to
13.7 MB/s, and over 33 at 12.7 to 12.9.

A comparison within one run, a minute apart, holds on a slow or busy runner where
a fixed number of milliseconds doesn't. If a case still can't tell step 2 from
step 3 there, it checks the counter and the setting only, and the doc says so in
a dated note.

*(Added 2026-12-30.)* Outgoing connections are such a case: on a runner the quiet
app's 95th percentile was 17 ms alone, 17 ms beside an app that opens as many as
it can, and 15 ms without the limit. It must still keep to the first goal, and the
control is the number: 512 open and the counter moves, against well over that
with the rule gone.

## If R8 moves apps into VMs of their own

[R8](../ROADMAP.md#r8--explore-lightweight-vms) may replace what is underneath,
not what is promised.

| Part | With a VM for each app |
|---|---|
| The table of limits, promises and ceilings (D1 to D4, D14), limits for a person (D16, D17), OD1 to OD4 and OD7 | Stays. Memory promised but not used is harder to share between VMs, so the promise may have to be larger |
| CPU weights and quotas, memory ceilings | Stays: a VM is a process in a cgroup on its host too |
| Disk and network speed | Firecracker has [rate limiters](https://github.com/firecracker-microvm/firecracker/blob/main/docs/design.md) for each disk and network interface. The numbers stay, the setting moves |
| Data size | A disk image of that size instead of a quota. D7 stays |
| Processes | Goes: they are the guest's own affair |
| Requests, output, builds by turn, limits kept with the app, the report, the operator's command, the console | Stays. Only the source of "ran out of memory" changes, since the guest's kernel does the killing |
| `limits.nix` | Stays: it asks what the quiet app notices. The steps that take a limit away change |

## Chunks

`RL1` first, because its numbers go into the others: the owner chose that order on
2026-12-30. `RL2` next, since what apps
really use takes weeks to collect, and because it brings the slice for each app
(D2) that `RL3` and `RL4` build on. After it, `RL3` to `RL8` don't need each
other. `RL8` is best early: its history starts on the day it is deployed.

| Chunk | What | Accepted when |
|---|---|---|
| `RL1` | **Measure.** The quiet and the loud app, a case for every row of the table, run on GitHub's runners (OD5). **A case is merged only together with a limit that passes it**, so it may come with a later chunk. A result that shows a weakness goes where `SECURITY.md` says, not in this repo | The owner has the results: the quiet app alone and beside each load, how much of a disk's speed a writer takes from the others, what the system's services need at the worst moment, and what an idle app takes. This doc has what follows from them, with the date: the numbers marked `RL1`, whether D6's cap is enough despite the shared journal (if not, D6 is revised before `RL4`), and whether D4's promise is right. The disk's own speed isn't among them: D6 starts with a cautious number, and the owner corrects it from `RL2`'s metrics. Nothing ran against the running platform |
| `RL2` | **A slice for each app and each person** (D2, D16), with today's limits, **and the report**: use, events, metrics, the MCP answers and `instructions.md` | The publisher sends the owners' numbers first, and a worker that doesn't know them yet still works. Then running apps move into their slice with one restart, and keep their data. Two persons' apps are in two groups, and no name reaches the VM. For each row of "What happens at a limit" that is enforced by then, the test drives an app into it, and the worker's answer names that limit and no other. An app that wasn't at a limit has no event. A false message printed by an app changes nothing. The events are there after a restart of the worker. The private side accepts the series |
| `RL3` | **Memory and CPU for all**: the three groups, ceilings, promises, weights, and each person's part. Ten deaths in an hour, and `start_app` (OD4, D18) | Apps that together want more than the ceiling: only one above its promise is ended, and Docker, Caddy, the worker, SSH and a running build aren't. Without the ceiling the control fails. The quiet app keeps to the first goal beside as many busy apps as there are cores, twice over. When one person's apps want more than 2 GB, one of theirs is ended and nobody else's. Someone with one busy app gets as much CPU as someone with five. One app too many is refused with a reason. An app that goes from below its promise to its limit as fast as it can, while no other is above its promise, is the one that is ended. An app that dies ten times in an hour stays down, also after a restart of the worker and a reboot, and its visitors get the page that says so. A deploy, a rollback and `start_app` each bring it back. Nine deaths don't stop it, and `start_app` is refused for an app that the operator stopped |
| `RL4` | **Disk**: speed, and the counting of D7 and D17 | The first goal while another app writes and syncs in `/data` as fast as it can, while it reads there, while it reads the files of its own image, and during a build. The reads go past the page cache, so that they reach the disk. A person who has filled everything they may leaves another able to deploy, and is refused with the list of their apps. Deleting an app and creating it again doesn't free the space of its data before the trash is emptied (revised 2026-12-30, see D17). A failed deploy still gets its data back, with the oldest copies gone |
| `RL5` | *(2026-12-30: its cases are in `nixos/tests/network-limits.nix`, to keep `limits.nix` short. For output, the control compares what the same lines cost Docker, because the quiet app may not notice on a machine with cores to spare.)* **Network, requests and output** (D8 to D10) | The first goal beside an app that sends, connects, prints or answers slowly without end. The loud app is held at its number, measured from outside it. `isolation.nix` passes unchanged, and a firewall reload keeps both the limits and the connections |
| `RL6` | **Limits for one app or person** (D12, D13, OD3) | Changed while the app runs: the same container, the new number in its cgroup and quota. It is still there after a deploy, a rollback, a reboot and `rebuild-all`. Above the maximum, or memory below the use, is refused. An app without an exception follows a new default |
| `RL7` | **Builds take turns** (D11) | While a build runs, one author asks for two deployments and then another for one: the other's is built before the first author's second. Deployments under way when the publisher is updated finish. Agents see how many are ahead |
| `RL8` | **Use and limits in the console** (D19, D20) | The creator sees, for an app driven into its memory limit, the bar, the line reaching the limit and the event at its time. Another person gets the same refusal as for an app that doesn't exist. A gap in the data is a gap in the line, also after the publisher changed its leader, and no point is there twice. Points older than 30 days are gone. A limit that isn't enforced yet isn't shown. The pages work without scripts, at the width of a phone, in light and dark, and with a screen reader, which gets the numbers as text. The owner has seen and accepted the look |

Each chunk ends with its cases in `limits.nix` failing when their limit is broken.
That is also when `README.md` gets the group or limit it added.

## Out of scope

- What a person may do in a day: deployments, new apps, downloads. The publisher
  limits that already.
- Protection from a flood of visitors. They are signed in and invited, and what is
  in front of the VM is the private side's.
- The size of the VM, how many people's 30 GB its disks have room for, and the speed of its disks: the private side's.
- More than one VM, or moving apps between VMs.
