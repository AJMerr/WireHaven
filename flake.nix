{
  description = "WireHaven: declarative Arch Linux deployment and monitoring for a home fleet";

  inputs = {
    nixpkgs.url = "github:NixOS/nixpkgs/nixos-unstable";
    flake-utils.url = "github:numtide/flake-utils";
  };

  outputs =
    { nixpkgs, flake-utils, ... }:
    flake-utils.lib.eachSystem [ "x86_64-linux" ] (
      system:
      let
        pkgs = import nixpkgs { inherit system; };
      in
      {
        devShells.default = pkgs.mkShell {
          packages = with pkgs; [
            go
            gopls
            postgresql_17
            # Lab: an isolated network where VMs PXE boot from a dev server.
            qemu_kvm
            dnsmasq
            iproute2
            socat
            passt
            util-linux
          ];

          WIREHAVEN_IPXE_EFI = "${pkgs.ipxe}/ipxe.efi";
          WIREHAVEN_OVMF_CODE = "${pkgs.OVMF.fd}/FV/OVMF_CODE.fd";
          WIREHAVEN_OVMF_VARS = "${pkgs.OVMF.fd}/FV/OVMF_VARS.fd";
        };
      }
    );
}
