package netboot

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"text/template"

	"github.com/ajmerr/wirehaven/internal/deploy"
	"github.com/ajmerr/wirehaven/internal/inventory"
	"github.com/ajmerr/wirehaven/internal/liveimage"
)

type HostLookup interface {
	ByMAC(ctx context.Context, mac net.HardwareAddr) (inventory.Host, error)
}

type DeploymentLookup interface {
	ForBoot(ctx context.Context, hostID int64) (deploy.Boot, bool, error)
}

// Boot serves the iPXE scripts that decide what a PXE-booting machine does. Unknown
// machines boot the live image to register, hosts with a queued deployment default to
// installing, and other hosts default to their local disk.
type Boot struct {
	// BaseURL is how hosts on the LAN reach this server over HTTP.
	BaseURL     string
	Hosts       HostLookup
	Deployments DeploymentLookup
	Live        *liveimage.Cache
}

func (b *Boot) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /boot.ipxe", b.chain)
	mux.HandleFunc("GET /boot/{mac}", b.script)
	mux.HandleFunc("GET /live/register.sh", b.agentScript(registerScript))
	mux.HandleFunc("GET /live/install.sh", b.agentScript(installScript))
	mux.Handle("GET /live/{release}/{path...}", b.Live)
}

func (b *Boot) chain(w http.ResponseWriter, r *http.Request) {
	render(w, chainScript, b)
}

type scriptData struct {
	*Boot
	MAC     string
	Release string
	Kernel  string
	Initrd  string
	Install deploy.Boot
}

func (b *Boot) script(w http.ResponseWriter, r *http.Request) {
	mac, err := net.ParseMAC(r.PathValue("mac"))
	if err != nil {
		http.Error(w, "invalid MAC", http.StatusBadRequest)
		return
	}
	release, ready := b.Live.Ready()
	data := scriptData{Boot: b, MAC: mac.String(), Release: release, Kernel: liveimage.Kernel, Initrd: liveimage.Initramfs}

	host, err := b.Hosts.ByMAC(r.Context(), mac)
	switch {
	case errors.Is(err, inventory.ErrNotFound) && !ready:
		render(w, waitScript, data)
		return
	case errors.Is(err, inventory.ErrNotFound):
		slog.Info("unknown machine booting live image to register", "mac", data.MAC)
		render(w, liveScript, data)
		return
	case err != nil:
		slog.Error("look up host", "mac", data.MAC, "err", err)
		render(w, localScript, data)
		return
	case !ready:
		render(w, localScript, data)
		return
	}

	install, queued, err := b.Deployments.ForBoot(r.Context(), host.ID)
	if err != nil {
		slog.Error("look up deployment", "host", host.ID, "err", err)
		render(w, localScript, data)
		return
	}
	if queued {
		slog.Info("host booting into its queued install", "host", host.ID, "deployment", install.ID)
		data.Install = install
		render(w, installMenuScript, data)
		return
	}
	render(w, menuScript, data)
}

func (b *Boot) agentScript(t *template.Template) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) { render(w, t, b) }
}

func render(w http.ResponseWriter, t *template.Template, data any) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if err := t.Execute(w, data); err != nil {
		slog.Error("render boot script", "template", t.Name(), "err", err)
	}
}

var chainScript = template.Must(template.New("chain").Parse(`#!ipxe
chain {{.BaseURL}}/boot/${netX/mac}
`))

const liveKernel = `kernel {{.BaseURL}}/live/{{.Release}}/{{.Kernel}} initrd=initramfs-linux.img archisobasedir=arch archiso_http_srv={{.BaseURL}}/live/{{.Release}}/ cms_verify=y ip=dhcp BOOTIF=01-${netX/mac:hexhyp}`

const liveInitrd = `
initrd {{.BaseURL}}/live/{{.Release}}/{{.Initrd}}
boot`

const liveBoot = liveKernel + ` script={{.BaseURL}}/live/register.sh` + liveInitrd

// The deployment id and token ride on the kernel command line, where the agent reads them.
const installBoot = liveKernel + ` script={{.BaseURL}}/live/install.sh wirehaven.deployment={{.Install.ID}} wirehaven.token={{.Install.Token}}` + liveInitrd

var liveScript = template.Must(template.New("live").Parse("#!ipxe\n" + liveBoot + "\n"))

var waitScript = template.Must(template.New("wait").Parse(`#!ipxe
echo WireHaven is still downloading the live image. Retrying in 30 seconds.
sleep 30
chain {{.BaseURL}}/boot.ipxe
`))

// A boot option that returns success makes UEFI firmware stop at its boot menu; returning
// an error makes it continue to the next boot option, the local disk.
const bootLocal = "exit 1"

var localScript = template.Must(template.New("local").Parse("#!ipxe\n" + bootLocal + "\n"))

var menuScript = template.Must(template.New("menu").Parse(`#!ipxe
menu WireHaven host {{.MAC}}
item local Boot from local disk
item live WireHaven live environment
choose --default local --timeout 5000 target || goto local
goto ${target}
:local
` + bootLocal + `
:live
` + liveBoot + "\n"))

var installMenuScript = template.Must(template.New("install-menu").Parse(`#!ipxe
menu WireHaven host {{.MAC}}
item install Install Arch Linux as {{.Install.Hostname}}, erasing {{.Install.Disk}}
item local Boot from local disk
choose --default install --timeout 5000 target || goto install
goto ${target}
:local
` + bootLocal + `
:install
` + installBoot + "\n"))

var registerScript = template.Must(template.New("register").Parse(`#!/bin/sh
set -eu
curl -fsSL --retry 5 -o /usr/local/bin/wirehaven-agent {{.BaseURL}}/dl/wirehaven-agent
chmod 0755 /usr/local/bin/wirehaven-agent
exec /usr/local/bin/wirehaven-agent register --server {{.BaseURL}}
`))

var installScript = template.Must(template.New("install").Parse(`#!/bin/sh
set -eu
curl -fsSL --retry 5 -o /usr/local/bin/wirehaven-agent {{.BaseURL}}/dl/wirehaven-agent
chmod 0755 /usr/local/bin/wirehaven-agent
exec /usr/local/bin/wirehaven-agent install --server {{.BaseURL}}
`))
