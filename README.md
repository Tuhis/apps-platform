# apps-platform

Lets a small group of invited friends publish small web apps from their AI
agents, each behind a shared login, without trusting the code they publish.

| Directory | What it is | State |
|---|---|---|
| `nixos/` | The VM that runs friends' containers under gVisor | In use |
| `cmd/worker`, `internal/worker` | The part in the VM that builds and runs apps | In use, by nobody yet |
| `cmd/publisher` | The part outside it that decides who may do what | Planned |
| `plugin/` | App templates (`plugin/templates`), later also a Claude Code plugin | Templates only |

The Kubernetes manifests and the design are in a private repo.

**This repo is public, and the VM deploys itself from `main`.** So:

- No secrets, and nothing about the private network it runs in.
- Merging to `main` is deploying. Pull requests must pass the `vm` workflow,
  which boots the VM and tries to break out of a container.

## The VM

```bash
cd nixos
nix flake check -L                                    # builds it, and runs the isolation test (needs KVM)
nix build .#nixosConfigurations.apps.config.system.build.toplevel
```

[comin](https://github.com/nlewo/comin) on the VM polls `main` about once a
minute and switches to it. The `vm` workflow also pushes a disk image,
`ghcr.io/tuhis/apps-vm`, which is used only when the VM's root disk is created
from scratch.

What keeps an app contained, from the inside out:

1. gVisor, which is Docker's default runtime here (`modules/containers.nix`).
2. A firewall in the VM: containers reach public web ports and two DNS servers,
   and neither the VM nor each other (`modules/firewall.nix`).
3. The VM itself.
4. A network policy outside the VM, which holds even if someone gets root in it.

Builds run code nobody has read too, so BuildKit runs inside the same kind of
gVisor container, a new one for each build (`internal/worker/build.go`).

## The worker

It takes orders from one client, over mTLS, and decides by itself how a
container is confined (`start` in `internal/worker/worker.go`). A deploy builds
the image, stops the old version, copies the app's data, and starts the new one.
If that doesn't answer over HTTP, the old version and its data come back.

It puts back every minute what should be running, so `docker stop` on an app
lasts no longer than that. To stop one for good, use the worker's `stop`. To stop
everything, stop `apps-worker` first, or the VM.

A deleted app's data stays in `/appdata/trash` for 14 days. If deploys are
refused because the disk is almost full, that is the first place to look.

```bash
go test ./...
cd nixos && nix build -L .#checks.x86_64-linux.worker   # publishes apps in a booted VM
```
