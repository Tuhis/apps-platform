# R8 — Explore lightweight VMs

**Scope**: whether each app should run in a small VM of its own, such as
Firecracker, instead of all of them under gVisor in one VM. This is an
investigation: it answers what reading and small experiments can answer, and
plans prototypes for the rest. It changes nothing that runs.

**Builds on**: the layers in the main [`README.md`](../README.md#the-vm), which
this doc calls layers 1 to 4: gVisor, the firewall in the VM, the VM, and the
network policy outside it.

**Chunk prefix**: `LV`.

*Revised 2026-12-30, after the owner's first answers: nested virtualization is fine,
and small VMs outside today's VM are explored too. The first version recommended to
stop at "keep what we have", and that is what the owner chose in the end, the same day.*

## Where this stands

**We keep gVisor in one VM.** The owner decided it on 2026-12-30, without the prototypes, so
what follows rests on reading and the [first look](#experiments) alone. What is known so far:

| | Isolation | Speed, in a [first look](#experiments) | Work |
|---|---|---|---|
| **gVisor in one VM** (today) | gVisor, then the VM | Starts fastest. Slowest at serving pages, apart from the combination | None new |
| **A small VM for each app, inside today's VM** | A small VM in place of gVisor, then the VM | Starts in 1.3-3.2 s, and serves 3 to 4.5 times as many pages as gVisor | Much: what Docker does for us now |
| **The same, with gVisor inside** | One wall more than any other | Starts in 5.5-9 s, and serves about 0.6 times as many pages as today | The most |
| **Outside today's VM** | One VM boundary around each app, and one wall less before the machine. [Several copies of today's VM](#outside-todays-vm) differ: as today, for each group of apps | Not measured. Without nesting, small VMs should do better than here | Much, most of it on the private side |

So serving pages speaks for a small VM alone, starting for gVisor, and isolation for
the combination. None of them is best at everything.

## Why

- **All apps share one kernel.** Whoever breaks out of gVisor and then takes over
  the VM's kernel has every app's data and secrets.
- **They share its fate.** All are down while the VM restarts. That is needed for
  a new kernel, not for a deploy or an update of Docker, which leaves containers
  running.

Small VMs inside today's VM help with the first and not with the second.

## What "done" means

| Goal | Verified by |
|---|---|
| The candidates and both places to run them are compared, from current sources | This doc |
| Each of the README's layers has an answer for each place: kept, weaker or gone | [What happens to each layer](#what-happens-to-each-layer) |
| The numbers that decide are set before the prototype is measured | [Thresholds](#thresholds) |
| Every option has numbers for start, memory and speed, from the same app | LV1 inside today's VM, LV2 outside it |
| "Switch", "combine", "move outside" or "keep" follows from the thresholds and the owner's choice | LV3, results added here |

## Questions for the owner

| # | Question | Recommendation | Answer |
|---|---|---|---|
| OD1 | May the VM that runs friends' code use nested virtualization? Without it, small VMs can't run inside it. | No: it weakens the wall around all apps, see [the price of nesting](#the-price-of-nesting). | **Yes, nesting is fine** (2026-12-30) |
| OD2 | Should small VMs outside today's VM be explored further? | No, because of the work on the private side. | **Yes.** Explore the options, how fast they are and what they protect against. Nothing is decided yet (2026-12-30) |
| OD3 | Is it a problem that all apps are down while the VM restarts? It decides how much the outside options are worth. | **No, for a hobby platform.** If it is, a second copy of today's VM is the cheapest answer (D4). | **No, it isn't a problem** (2026-12-30) |
| OD4 | Where may the outside options be measured (LV2)? Numbers from a nested or a busy machine say little about them. | **A machine with KVM and nothing else on it, for a day or two.** It needs no access to anything private. If there is none, a throwaway corner of the private side at a quiet hour, removed afterwards. | **Nowhere for now** (2026-12-30), so LV2 waits |

## The candidates

Checked 2026-12-30.

| Candidate | What it is | For us |
|---|---|---|
| **gVisor in one VM** (today) | A kernel in user space, for each app. Its `systrap` platform is [the one recommended inside a VM](https://gvisor.dev/docs/architecture_guide/platforms/), and needs no nested virtualization | The baseline |
| **[Firecracker](https://github.com/firecracker-microvm/firecracker)** 1.19.0 | A small VMM in Rust with [few devices](https://github.com/firecracker-microvm/firecracker/blob/main/docs/device-api.md) and a [jailer](https://github.com/firecracker-microvm/firecracker/blob/main/docs/prod-host-setup.md) around it | It knows nothing of images, `/data` or logs: that is ours to build. No shared directories, only disks. [It is "not well tested" inside a VM](https://github.com/firecracker-microvm/firecracker/blob/main/docs/prod-host-setup.md#nested-virtualization), and its makers recommend bare metal for production |
| **[Cloud Hypervisor](https://github.com/cloud-hypervisor/cloud-hypervisor)** 55.0 | A Rust VMM with more devices, virtiofs among them | `/data` could stay a directory. Faster than Firecracker in our first look. More devices mean more to attack |
| **[Kata Containers](https://github.com/kata-containers/kata-containers)** 4.5.0 | Runs a container in a VM, with one of several VMMs, behind containerd's interface | Closest to a drop-in: Docker can use it as a runtime, so the worker would hardly change. But [with Docker only the deprecated Go runtime is documented, tested with QEMU alone](https://github.com/kata-containers/kata-containers/blob/4.5.0/docs/how-to/how-to-use-kata-with-docker.md). It adds the most parts: a shim, an agent in the guest and often virtiofsd. Made for Kubernetes, so it matters most for the outside |
| [KubeVirt](https://kubevirt.io/) | Runs full VMs under Kubernetes, with QEMU. Runs the platform's VM today | Only for the outside |
| [libkrun](https://github.com/containers/libkrun), [microsandbox](https://github.com/superradcompany/microsandbox), [smolvm](https://github.com/smol-machines/smolvm) | A VMM as a library, and tools for sandboxes around small VMs | Made for a developer's machine or an agent's sandbox. Nothing here that Firecracker lacks for us |
| [urunc](https://github.com/urunc-dev/urunc) | A container runtime for unikernels | Friends publish ordinary Dockerfiles |

**Small VMs aren't without holes.** Firecracker published
[three advisories in 2026](https://github.com/firecracker-microvm/firecracker/security/advisories),
one of them an [out-of-bounds write from the guest](https://github.com/firecracker-microvm/firecracker/security/advisories/GHSA-776c-mpj7-jm3r).
Kata had [many more](https://github.com/kata-containers/kata-containers/security/advisories),
among them an [escape from the guest to root on the host through virtiofs](https://github.com/kata-containers/kata-containers/security/advisories/GHSA-2gv2-cffp-j227).
So what counts is how many independent walls there are, and how soon each is
patched.

## Isolation

gVisor and a small VM fail in different ways, which is why combining them is worth
more than exchanging one for the other.

| Attack | gVisor alone | Small VM instead of gVisor | gVisor in a small VM |
|---|---|---|---|
| A bug in Linux's system calls, used directly by the app | **Stopped**: the app talks to gVisor's kernel | Takes over the app's own guest kernel, and nothing else yet | **Stopped** |
| A bug in gVisor itself | Leads to the VM's kernel, through gVisor's own seccomp filter | Doesn't apply | **Contained** in that app's small VM |
| A bug in the VMM or its virtual devices | Doesn't apply | Leads to the VM, inside the jailer | Needs a break out of gVisor first |
| A bug in KVM | Doesn't apply in the VM: nothing there runs guests | Reachable once the app has its guest's kernel | Needs a break out of gVisor first |
| Forged packets: another app's address, ARP | The app gets no raw access to the network | **Possible**: whoever has the guest's kernel sends what they like | Needs a break out of gVisor first |
| CPU side channels between apps | [gVisor leaves them to the host](https://gvisor.dev/docs/architecture_guide/security/) | Left to the host too. Firecracker's guide [asks for hyper-threading off](https://github.com/firecracker-microvm/firecracker/blob/main/docs/prod-host-setup.md) | The same |
| Abuse of what is allowed, such as web requests | Not stopped | Not stopped | Not stopped |

An app has to take over its guest's kernel before it can attack the VMM or KVM
seriously. Without gVisor in front, all of Linux's system calls are there to try.
A hostile app can be root in its container, though without capabilities, and Linux
gets fixes for that kind of bug all the time.

### The price of nesting

A VM can run VMs only if the hypervisor beneath it plays along, with code that is
otherwise idle. That code had several escapes in 2026:

- [CVE-2026-53359](https://www.cve.org/CVERecord?id=CVE-2026-53359), Intel and AMD:
  a bug from 2010. The [author's write-up](https://github.com/V4bel/Januscape)
  describes a takeover of the host by a guest that has nested virtualization.
- [CVE-2026-64561](https://www.cve.org/CVERecord?id=CVE-2026-64561): the same from
  [another bug](https://github.com/V4bel/Zapscape), mostly on AMD.
- [CVE-2026-99312](https://www.cve.org/CVERecord?id=CVE-2026-99312), AMD only.

All three have fixes, and the first two need control of the kernel of the VM that
runs the small VMs. So they are of no use to an app that is still inside its
sandbox. But today, whoever takes over the VM still faces layers 3 and 4, and
these bugs go around both. Firecracker's guide
[recommends turning nested virtualization off](https://github.com/firecracker-microvm/firecracker/blob/main/docs/prod-host-setup.md#nested-virtualization)
on its hosts.

## The two places to run them

The outside here is a small VM for each app on the private side (O1 and O2
[below](#outside-todays-vm)). O3 and O4 differ, as the text after the tables says.

| | Inside today's VM | Outside it (O1, O2) |
|---|---|---|
| Needs | `/dev/kvm` in the VM, so nested virtualization from the hypervisor beneath | KVM on the machines outside, and something there that creates VMs on request |
| Changes on the private side | One setting | The network policy, disks, routing, metrics, and who may create VMs |
| Who starts apps | The worker, as today | Not the worker, unless it gets rights on the private side. Otherwise a new trusted service |
| Hardware between apps | Yes | Yes |
| All apps down at once | Yes, as today | No, except when the machine restarts |
| Speed | Nested: every exit from a small VM costs more | Not nested |

### What happens to each layer

| Layer | Inside, gVisor replaced | Inside, combined | Outside (O1, O2) |
|---|---|---|---|
| 1. gVisor | **Gone.** A guest kernel, a VMM and KVM stand in its place | Kept, with a small VM around it | Gone or kept, as inside |
| 2. The firewall in the VM | Kept: `firewall.nix` refuses every interface that isn't the uplink, so also a small VM's. **Weaker** until each interface also has its address pinned, because a guest can forge packets | Kept. The addresses should be pinned here too | **Gone.** There is no VM around the apps to hold it. Its rules, and "no app reaches another", must be written again on the private side |
| 3. The VM | Kept, but **weaker**: nesting gives whoever takes it over more to attack | The same: **weaker** | **Gone** as a second wall. An app's small VM is the only one between it and the machine |
| 4. The network policy outside | The policy is unchanged. An escape through the hypervisor goes around it, as it would today, so it is **as weak as layer 3** | The same | Kept, but it must cover each app's VM from its first packet |
| Builds in a container of their own | Unchanged at first. BuildKit could move to a small VM later | Unchanged | Unchanged: they stay in today's VM, which is kept for them |

**O3**, a machine only for apps, still has the worker and `firewall.nix`, so layer 2 is
kept, with the addresses pinned. gVisor is gone or kept, as inside. Layer 3 is gone as a second wall, as in O1 and O2, and
layer 4 has to be enforced outside the machine. All apps are down while it restarts.

**O4**, several copies of today's VM, keeps all four layers as they are. Hardware stands
between the groups of apps, not between the apps of one group, and each group can restart
by itself.

Every small VM weakens something, wherever it runs. Inside, combined, is the only way
that adds walls in front of the app and removes none.

## Outside today's VM

Four ways, all without nesting:

| | How | What stands between an app and the machine | What it needs |
|---|---|---|---|
| **O1. A KubeVirt VM for each app** | The way the platform's VM runs today, but small: a kernel, the app's files and nothing else | The guest's kernel, QEMU and KVM | A trusted part that creates VMs, a registry for the apps' images, a disk for each `/data`. KubeVirt [sets aside about 240 MB for each VM](https://github.com/kubevirt/kubevirt/blob/v1.9.1/pkg/hypervisor/kvm/hypervisorbackend.go) beside the guest's own memory |
| **O2. A Kata pod for each app** | An ordinary pod with [a runtime class](https://kubernetes.io/docs/concepts/containers/runtime-class/) that puts it in a small VM | The guest's kernel, then the VMM (one of several) and KVM | As O1. Also Kata installed on the machines themselves, where its shim runs as root |
| **O3. A machine only for apps** | This repo's NixOS on its own hardware, with the worker and Firecracker or Cloud Hypervisor | The guest's kernel, the VMM in its jailer, and KVM. gVisor inside would add a wall | The hardware, and a network that treats it as hostile: today's layer 4 has to be enforced outside the machine |
| **O4. Several copies of today's VM** | Apps are spread over two or more VMs like today's | As today | A publisher that knows several workers, and memory for each system |

**What they have in common**

- **Hardware between apps.** Taking over one app's VM gives nothing of another app's.
  In O4 that holds between the groups only. No shared fate either, except in O3, and
  within a group in O4.
- **One wall less before the machine** in O1 to O3. Today an app must get through
  gVisor and the VM's kernel, and then the hypervisor. There it is its own guest's
  kernel, which is no real obstacle, and then the hypervisor. What it lands on is a
  machine outside, not a VM that holds nothing. gVisor inside the guest gives that
  wall back, at the price measured below.
- **O1 and O2 need a trusted part that starts apps** (D3). The publisher already runs
  on the trusted side and gives the worker its orders. A small service beside it could
  take the same orders and create VMs of one fixed shape. It would be the only one with
  that right, and only for that one place.
- **In O1 and O2, building stays in today's VM.** The publisher fetches the image from
  the worker, as it does with logs and data, and puts it in a registry outside. The VM
  still connects to nothing private. What unpacks the image outside must treat it as
  hostile. In O3 builds need a small VM of their own, and in O4 each copy builds for its
  own apps.
- **In O1 and O2, the rules of `firewall.nix` have to hold for each app's VM from
  outside**, from its first packet: public web ports and two DNS servers, no other app,
  nothing private. The isolation test can't reach that, so the private side needs one of
  its own that tries the same things.

**What others measured.** A [comparison from 2026](https://computingforgeeks.com/gvisor-vs-kata-containers-vs-runc/),
on a nested VM, had Kata with QEMU at 4.6 s to start, 180 MB for an idle container and
2,000 requests a second from nginx. gVisor had 0.6 s, 31 MB and 4,700. That is the
opposite of our order for requests, so it depends on the VMM and its network. A full
Ubuntu VM took 29 s and 718 MB.

## What each option means in practice

| | Today | A small VM for each app |
|---|---|---|
| **`/data`** | A directory on XFS with a project quota. Copied by reflink in no time | With Firecracker, a disk image for each app. Its size is the limit, so no quota is needed, and a reflink of the file copies it while the app is stopped. Changing the limit means growing a filesystem |
| **Downloading data** | The worker pauses the app, copies the directory and reads it | **A new danger**: the worker must not mount a disk that an app wrote, because the VM's kernel would then read a hostile filesystem. A small helper VM has to read it |
| **Images** | Docker unpacks them | Each has to become a read-only disk. Building stays as it is |
| **Network** | A Docker network for each app, and a port on loopback | A tap interface for each app, with its address and MAC pinned, and the worker or Caddy connects to it. No Docker network |
| **Secrets** | Environment variables | Must be handed to the guest, not put on its kernel's command line, where every process in it can read them |
| **Logs** | Docker's JSON files, read by time | The guest's console or a vsock, which we write to files with a limit, times and rotation |
| **Start, stop, crash** | Docker | Ours: restarts, exit codes, "ran out of memory" and pausing, which `worker.go` all takes from Docker today |
| **The guest's kernel** | None. The VM's own comes with `flake.lock` | One more kernel to patch. A new one counts only when each app has restarted |
| **Updates of the VMM** | None | [Six months of support for a Firecracker release](https://github.com/firecracker-microvm/firecracker/blob/main/docs/RELEASE_POLICY.md) |

With Kata, Docker keeps most of its jobs, and its own parts come instead.

**The updates are the real work for one person.** Firecracker supports a release for
six months, about as long as NixOS supports one of its own. So a version that comes
with a NixOS release runs out of support during it, and we would have to follow the
VMM's releases ourselves, beside those of NixOS. The guest's kernel is another one to
follow.

## Experiments

Done on 2026-12-30 on a development machine that is a VM itself, so its small VMs
are nested, as they would be on the platform. Nothing of the platform was touched.

The app is the plugin's Python template, with one virtual CPU and 512 MB for each
small VM. gVisor uses `systrap`, as on the platform, and is started by `runsc` without
Docker. Firecracker is 1.19.0 and Cloud Hypervisor 54.2, both with a 6.1
guest kernel from Firecracker's own tests, and without the jailer. Medians, or the
range where two runs differed a lot:

| | gVisor | Firecracker | Cloud Hypervisor | gVisor in Firecracker |
|---|---|---|---|---|
| Start until it answers over HTTP | 0.7 s | 2.5 s | 1.3 s | **9.3 s** |
| Memory of one idle app | 137-164 MB | 100 MB | 109 MB | 156 MB |
| Pure computing | 0.63 s | 0.98 s | 0.67 s | Not measured |
| 20,000 file lookups | 0.09-0.30 s | 0.07 s | 0.06 s | Not measured |
| Starting 100 processes | 0.7-1.5 s | 0.22 s | 0.10 s | Not measured |
| 200 commits in SQLite | 1.7 s | 3.1-4.4 s | 2.0 s | Not measured |
| First use of 200 MB of memory | 0.38 s | **2.6 s** | 0.64 s | Not measured |

- **These are a first look, not the prototype's result.** Each comes from one to six
  runs, on a machine that others were using too. In busier rounds before, the times
  were longer and spread widely.
- gVisor had no CPU limit here, and the small VMs had one CPU. Docker, limits and
  the jailer are missing, and nothing was tuned.
- **Files and processes are faster in a small VM.** gVisor's system calls cost more.
- **Memory that is used for the first time is slower** in a small VM, most of all in
  Firecracker. Nesting makes each such page expensive.
- **The combination works**: gVisor with `systrap` runs unchanged in the guest.

**A second round**, the same day, for what an app's visitors notice. Each kind was
held to one CPU, VMM included, and asked by four connections at a time for 5 or 6
seconds. Medians of three rounds, on a machine that was busier than before. Firecracker
had the boot flags that it uses by default, which made it no faster.

| | gVisor | Firecracker | Cloud Hypervisor | gVisor in Cloud Hypervisor |
|---|---|---|---|---|
| Pages per second | 117 | 330 | 523 | **68** |
| Its 99th percentile | 60 ms | 55 ms | 26 ms | 129 ms |
| Writes to SQLite per second | 28 | 35 | 23 | 15 |
| Memory for each of 6 idle apps | 102 MB | 98 MB | 105 MB | 150 MB |
| Start until it answers | 1.5 s | 3.2 s | 2.1 s | 5.5 s |

- **A small VM alone serves 3 to 4.5 times as many pages as gVisor.** Writes are about
  the same: there the disk decides.
- **The combination pays for both walls**: about 0.6 times as many pages as gVisor and
  half as many writes.
- **Memory is no argument for or against a small VM alone**, with idle apps. With six,
  gVisor shares its own program between them, which one app alone doesn't show. The
  combination needed 1.5 times as much as gVisor.
- What a guest's file cache adds after a while was not measured.

**CI is a risk of its own.** The isolation test boots the platform's VM on a CI
machine that is a VM too, so a small VM in it is the third level. We tried that: a
VM from the NixOS test driver on this machine, with Firecracker in it. It works, but
a guest that does nothing except print a line needed 43 s to get that far, more than
the 30 s that the worker gives an app to answer, and the 20 s that it gives in
`worker.nix`. GitHub's machines have other
CPUs and may do better, so LV1 begins there.

## Decisions

| # | Decision | Why |
|---|---|---|
| D1 | **Keep gVisor in one VM.** *(2026-12-30: the owner's decision, which closes R8. Before it, this held only until LV3.)* | It weakens no layer and costs nothing more to run. |
| D2 | **A small VM instead of gVisor is measured, but isn't equal to it.** It removes layer 1, so it can only win by the owner's choice, not by speed alone. *(2026-12-30: was ruled out.)* | Each stops what the other doesn't, and a change must not take away a layer because another would still hold. |
| D3 | **Nothing in today's VM gets rights on the private side.** For O1 and O2, a trusted part outside creates the VMs. | Today the VM holds nothing that is of use outside it. Whoever took over a worker with such rights could create VMs there. |
| D4 | **Against shared fate alone, O4 comes first.** | The same modules, tests and updates, and all four layers for each half. |
| D5 | **Both Firecracker and Cloud Hypervisor are prototyped inside.** *(2026-12-30: was Firecracker, with the other beside it.)* | Firecracker has the fewest devices to attack, Cloud Hypervisor started faster in both rounds, and served more pages in the one that measured them. Firecracker wrote more to SQLite there. |
| D6 | **Prototypes never run on the platform's VM.** They are branches, tried on a development machine. | Every merge to `main` deploys. |

## The prototypes

### Inside today's VM (LV1)

**First, CI**: a small VM in the isolation test on GitHub's machines. If an app in it
can't answer there within the 20 s that `worker.nix` allows, T2 has failed. The owner then decides whether another way
to test is good enough, before more is built.

**Then**: a branch where the worker starts an app in two ways, `micro` (a small VM) and
`combined` (a small VM with gVisor inside), beside today's `runsc`. The VMM runs under a
jailer, with a user of its own for each app. An app has a read-only disk made from its
image, a disk for `/data`, one tap interface with a pinned address, and its console as
its log. Deploy, rollback, stop, limits, logs and the data download all work, because
`worker.nix` tests them. Building stays as it is.

### Outside it (LV2)

Only measured, not built into the platform: the same app as a small KubeVirt VM (O1), a
Kata pod with Cloud Hypervisor (O2), and `micro` and `combined` on the machine itself
(O3), beside today's VM on that machine. Without nesting, and with nothing else running
(OD4). O4 needs no measuring: it is today's setup twice.

### What to measure

For each way, alternating between them on the same idle machine, with the plugin's Python
and Node templates:

- From the start command until the app answers over HTTP, 20 times each. Inside, also
  until 25 apps answer after a reboot.
- Memory of the whole machine with 25 idle apps, less that without apps. Again after
  each has read 300 MB of files.
- Requests per second and the 99th percentile for a page, and for one that writes to
  SQLite.
- Small file reads, starting processes, and pure computing.
- What an app can attack at each wall: the devices and system calls that are open to it,
  and the advisories of the last two years.
- The lines of code that are ours, and the parts to update.

### Thresholds

Set on 2026-12-30, before the prototypes exist, and not to be moved to fit their
numbers. T3 to T5 were written during the first look and before its second round.
"Today" is `runsc`, measured in the same run.

| # | Threshold |
|---|---|
| T1 | The machines beneath have the fixes for the bugs under [the price of nesting](#the-price-of-nesting). For the inside only |
| T2 | `isolation.nix` and `worker.nix` pass in GitHub's CI, with nothing loosened and the new cases under [Containment](#containment). For the outside: the same attempts are refused from an app's VM, each paired with one that succeeds |
| T3 | Start until it answers: median at most 2 s more than today, and the slowest of 20 under 10 s. Inside, 25 apps answer within 3 minutes after a reboot |
| T4 | Memory with 25 idle apps: at most 1.25 times today's. After reading files: every app stays within the limit it was given |
| T5 | Requests per second, with and without SQLite: at least 0.7 times today's |
| T6 | At most 800 more lines of Go for us, without tests |
| T7 | Updates of the VMM and the guest's kernel come as pull requests by themselves, and the tests are enough to merge them |

In the first look, a small VM alone met T3's median and T5. The combination missed both,
and with six idle apps it was over T4's 1.25 times too. T4 is for 25 apps, so that is a
hint and not a result.

**The verdict** (LV3)

*2026-12-30: **keep**. It is the owner's choice and doesn't follow from the thresholds,
because the prototypes weren't built. If they ever are, the rules are these:*

- **Combine**, if `combined` passes all of them.
- **Switch**, or **move outside**, only if that way passes all of them **and** the owner
  finds what it gains worth the wall that is lost. The README's layers are rewritten in
  the same pull request.
- **Keep**, otherwise. Also if the results are unclear.

No threshold covers how much larger [R7's promises](#what-it-means-for-r7) would have to
be, so the owner weighs that too.

## What it means for R7

[R7](07-resource-limits.md) can go ahead. It keeps all limits in one table without
Docker's words for them, so what is underneath can change.

If small VMs came, these would change:

| Limit | With R7 | In a small VM |
|---|---|---|
| Memory | A cgroup. What an app frees goes back to the others | Fixed when it starts. The guest fills it with its file cache and [gives it back only if it cooperates](https://github.com/firecracker-microvm/firecracker/blob/main/docs/ballooning.md), so what R7 promises each app would have to be larger, and at worst its whole limit and the VMM's own memory. The cgroup stays, around the VMM, and must be larger than the guest |
| Running out | The kernel or the worker ends the app, and its slice's counters say why | It happens inside the guest, and the worker doesn't hear of it |
| CPU | A cgroup's share | The same, around the VMM, and a whole number of virtual CPUs |
| Processes | A cgroup | Inside the guest, where they hurt only that app |
| Disk space | A project quota | The size of the disk |
| Disk and network speed | A cgroup for the disk, the firewall for the network | Firecracker's own [rate limiters](https://github.com/firecracker-microvm/firecracker/blob/main/docs/design.md), for each disk and interface |

R7's numbers for memory would have to be measured again, its promises first. The larger
they are, the fewer apps fit, and the less is left of letting the limits add up to more
than the VM has (R7's OD1). At worst, five apps of 512 MB would no longer fit in the 2 GB
that R7 gives each person (its D16), so the owner would have to change one of the two
(its OD7). LV1's memory after reading files would show how much larger.

**Stopping unused apps and starting them on a visit**, which R7 leaves to this
comparison: gVisor suits it best, because it started fastest, in 0.7 to 1.5 s without
Docker. A small VM took 1.3 to 3.2 s, and the combination 5.5 to 9 s. So it needs no
small VMs, and is no reason for them.

## Considered and rejected

| Option | Why not |
|---|---|
| Kata inside today's VM | The least code for us, but the most parts from others. Its documented way with Docker is a runtime it has [deprecated](https://github.com/kata-containers/kata-containers/blob/4.5.0/docs/how-to/how-to-use-kata-with-docker.md) |
| gVisor's own KVM platform | It needs nested virtualization too, and gVisor's makers [recommend `systrap` inside a VM](https://gvisor.dev/docs/architecture_guide/platforms/). It isn't a VM boundary around the app either |
| One full NixOS VM for each app | A whole system to update and pay memory for, per app. O1 is the same without the system |
| gVisor pods outside, without a VM | The only wall between an app and the machine would be gVisor |
| `/data` over virtiofs | One more program outside the guest that reads what the app sends it. Kata's escape above was there |
| Starting apps from a memory snapshot | Fast, but every copy wakes up with the same random state. A small VM alone starts within a few seconds anyway. The combination would gain more, but the random state remains |

## Containment

**Nothing changes for an app now**: this doc changes no code. If small VMs come, this
is what a hostile app could try, beyond what the tests try today:

| Attempt | What should stop it | Test |
|---|---|---|
| Take another app's address, or answer ARP for it | Address and MAC pinned for each tap interface, in `firewall.nix` | New in `isolation.nix`: a guest with root sends from another address and gets no answer, and from its own it does |
| Reach the VM through its tap interface | Layer 2, which refuses interfaces it doesn't know | The existing cases, run from a small VM |
| Attack the VMM | gVisor first; then the jailer: its own user, namespaces and seccomp | New: the VMM's process has its own user, a seccomp filter and no other app's files |
| Attack the hypervisor beneath from inside the small VM | The guest's CPU shows no virtualization | New: no `vmx` or `svm` in a guest, while the VM has it |
| Give the worker a hostile disk to read | The worker never mounts it | New in `worker.nix`: a broken filesystem in `/data` fails the download and nothing else |
| Fill the VM's disk or memory | The disk's size, and a cgroup around the VMM | The existing cases |

## Chunks

LV1 and LV2 don't need each other. The owner dropped both and chose "keep" (2026-12-30),
as the note under [the verdict](#thresholds) says.

| # | What | Accepted when |
|---|---|---|
| LV0 | This doc | The owner has answered OD1 and OD2, and the answers are here |
| LV1 | The prototype inside today's VM, on a branch. CI first | T2 has a result from CI. If it passed, an app can be deployed, used, rolled back and stopped in all three ways on a development machine, and every threshold has its number here. The branch isn't merged |
| LV2 | O1 to O3 measured on a machine without nesting. Needs OD4 | Every way has its numbers here, with the versions and the kind of machine, or a note why it couldn't run. What was set up is gone |
| LV3 | Decide | The verdict follows from the thresholds and the owner's choice, or a dated note says why not. "Combine", "switch" and "move outside" get a roadmap item and a design of their own, "keep" closes R8 |

## Out of scope

- Changing or building anything on the private side. This doc says only what it
  would have to offer.
- Limits themselves, which are R7's.
- Encrypted VMs (SEV-SNP, TDX). They protect a guest from its host, and here it is
  the other way round.
