# WireHaven

NixOS-style reproducibility on a mutable Arch Linux fleet.

WireHaven is a self-hosted PWA for your homelab:

- **Deploys** fully configured Arch Linux to machines on your network over PXE. You choose the bundles (for example, "Gaming": Nvidia drivers, Steam, Discord, the CachyOS kernel) and a look (dotfiles), and after the install you log in to a finished desktop.
- **Keeps machines reproducible without locking them down.** `pacman -S` still works. WireHaven tracks what it manages, shows drift, lets you capture ad-hoc changes into bundles, and rolls out updates only to the hosts you choose.
- **Monitors** host health, network traffic and security, with each kind of monitoring switchable per host.
- **One-click SSH** into any host, from the browser or your native terminal.

> Status: early development. Machines that network-boot are discovered and inventoried; deployment comes next.

## Development

Everything runs from the Nix dev shell:

```sh
nix develop
scripts/lab            # or scripts/lab --headless
```

The lab starts a WireHaven server and a VM on an isolated, rootless virtual network (no root, no changes to your machine's network). The VM PXE boots, loads the Arch live environment and registers itself. The admin UI is at http://127.0.0.1:8080. State and logs live in `.lab/`.

## License

[AGPL-3.0](LICENSE)
