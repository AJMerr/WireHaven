# WireHaven

NixOS-style reproducibility on a mutable Arch Linux fleet.

WireHaven is a self-hosted PWA for your homelab:

- **Deploys** fully configured Arch Linux to machines on your network over PXE. You choose the bundles (for example, "Gaming": Nvidia drivers, Steam, Discord, the CachyOS kernel) and a look (dotfiles), and after the install you log in to a finished desktop.
- **Keeps machines reproducible without locking them down.** `pacman -S` still works. WireHaven tracks what it manages, shows drift, lets you capture ad-hoc changes into bundles, and rolls out updates only to the hosts you choose.
- **Monitors** host health, network traffic and security, with each kind of monitoring switchable per host.
- **One-click SSH** into any host, from the browser or your native terminal.

> Status: early development. Machines that network-boot are discovered and inventoried; deployment comes next.

## Running

WireHaven runs with Docker Compose on a Linux machine wired to the same network as the machines it manages. It answers PXE alongside your router's DHCP, so the router needs no changes.

```sh
echo WIREHAVEN_NETBOOT_INTERFACE=enp3s0 > .env   # the LAN interface
docker compose up -d --build
```

The admin UI listens on http://127.0.0.1:8080. Machines that boot from the network appear there once they register. The firewall must allow UDP 67, 69 and 4011 and TCP 8081 on that interface.

To install a machine, open it in the host list and choose **Deploy Arch Linux**:

1. Pick the hostname, the disk, the first user and the region.
2. Retype the hostname and the disk's serial to confirm. The disk is erased.
3. Boot the machine from the network.

The install takes a few minutes and streams its progress to the host list. Then the machine reboots into Arch Linux with KDE Plasma. Packages come through WireHaven's cache, so later installs are faster.

Machines must use UEFI with Secure Boot off and keep network boot first in their boot order. WireHaven's boot menu then starts the local disk unless an install is queued.

## Development

Install the dev tools from your distro, or enter the Nix dev shell with `nix develop`. On Arch:

```sh
sudo pacman -S --needed go postgresql qemu-base dnsmasq socat passt edk2-ovmf ipxe
```

Then start the lab:

```sh
scripts/lab            # or scripts/lab --headless
```

The lab starts a WireHaven server and a VM on an isolated, rootless virtual network (no root, no changes to your machine's network). The VM PXE boots, loads the Arch live environment and registers itself. The admin UI is at http://127.0.0.1:8080. State and logs live in `.lab/`.

To test the Docker deployment against libvirt VMs instead:

```sh
scripts/vm-lab up                                  # isolated network on virbr-wh
WIREHAVEN_NETBOOT_INTERFACE=virbr-wh docker compose up -d --build
scripts/vm-lab vm pxe1                             # a UEFI VM that PXE boots
scripts/vm-lab down                                # remove the lab's VMs and network
```

## License

[AGPL-3.0](LICENSE)
