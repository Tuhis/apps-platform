# apps-platform

Lets a small group of invited friends publish small web apps from their AI
agents, each behind a shared login, without trusting the code they publish.

| Directory | What it is | State |
|---|---|---|
| `nixos/` | The VM that runs friends' containers under gVisor | In use |
| `cmd/worker`, `cmd/publisher` | The part in the VM that builds and runs apps, and the part outside it that decides who may do what | Planned |
| `plugin/` | Claude Code plugin and app templates | Planned |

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
