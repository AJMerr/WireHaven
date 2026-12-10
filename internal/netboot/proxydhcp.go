// Package netboot gets PXE-booting machines from firmware into iPXE and on to a WireHaven boot script.
package netboot

import (
	"context"
	"log/slog"
	"net"
	"slices"
	"strings"

	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/insomniacslk/dhcp/dhcpv4/server4"
	"github.com/insomniacslk/dhcp/iana"
	"golang.org/x/sync/errgroup"
)

const (
	ipxeBinary = "ipxe.efi"
	// Firmware and iPXE send a follow-up request here after receiving a proxy offer.
	proxyDHCPPort = 4011
)

// ProxyDHCP answers PXE clients alongside the network's existing DHCP server without handing out addresses.
type ProxyDHCP struct {
	Interface string
	IP        net.IP
	// ScriptURL is where iPXE fetches its boot script once it is running.
	ScriptURL string
}

func (p *ProxyDHCP) Serve(ctx context.Context) error {
	offers, err := server4.NewServer(p.Interface, &net.UDPAddr{Port: dhcpv4.ServerPort}, p.handler(dhcpv4.MessageTypeDiscover, dhcpv4.MessageTypeOffer))
	if err != nil {
		return err
	}
	acks, err := server4.NewServer(p.Interface, &net.UDPAddr{Port: proxyDHCPPort}, p.handler(dhcpv4.MessageTypeRequest, dhcpv4.MessageTypeAck))
	if err != nil {
		offers.Close()
		return err
	}

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		<-ctx.Done()
		offers.Close()
		acks.Close()
		return nil
	})
	g.Go(offers.Serve)
	g.Go(acks.Serve)
	slog.Info("proxyDHCP listening", "interface", p.Interface, "ip", p.IP)
	err = g.Wait()
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (p *ProxyDHCP) handler(accept, reply dhcpv4.MessageType) server4.Handler {
	return func(conn net.PacketConn, peer net.Addr, req *dhcpv4.DHCPv4) {
		if req.MessageType() != accept || !strings.HasPrefix(req.ClassIdentifier(), "PXEClient") {
			return
		}
		if !slices.ContainsFunc(req.ClientArch(), isUEFIx64) {
			slog.Debug("ignoring PXE client: not x86-64 UEFI", "mac", req.ClientHWAddr.String(), "arch", req.ClientArch())
			return
		}

		bootFile := ipxeBinary
		if slices.Contains(req.UserClass(), "iPXE") {
			bootFile = p.ScriptURL
		}
		resp, err := dhcpv4.NewReplyFromRequest(req,
			dhcpv4.WithMessageType(reply),
			dhcpv4.WithServerIP(p.IP),
			dhcpv4.WithOption(dhcpv4.OptServerIdentifier(p.IP)),
			dhcpv4.WithOption(dhcpv4.OptClassIdentifier("PXEClient")),
			dhcpv4.WithOption(dhcpv4.OptBootFileName(bootFile)),
			// The PXE spec requires echoing the client's machine identifier.
			dhcpv4.WithOptionCopied(req, dhcpv4.OptionClientMachineIdentifier),
		)
		if err != nil {
			slog.Error("build proxyDHCP reply", "err", err)
			return
		}
		resp.BootFileName = bootFile
		if _, err := conn.WriteTo(resp.ToBytes(), peer); err != nil {
			slog.Error("send proxyDHCP reply", "mac", req.ClientHWAddr.String(), "err", err)
			return
		}
		slog.Info("PXE client answered", "mac", req.ClientHWAddr.String(), "type", reply, "boot", bootFile)
	}
}

func isUEFIx64(a iana.Arch) bool {
	return a == iana.EFI_X86_64 || a == iana.EFI_BC
}
