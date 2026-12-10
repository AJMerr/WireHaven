package netboot

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"text/template"

	"github.com/ajmerr/wirehaven/internal/inventory"
	"github.com/ajmerr/wirehaven/internal/liveimage"
)

type HostLookup interface {
	ByMAC(ctx context.Context, mac net.HardwareAddr) (inventory.Host, error)
}

// Boot serves the iPXE scripts that decide what a PXE-booting machine does.
// Unknown machines boot the live image to register; known hosts default to their local disk.
type Boot struct {
	// BaseURL is how hosts on the LAN reach this server over HTTP.
	BaseURL string
	Hosts   HostLookup
	Live    *liveimage.Cache
}

func (b *Boot) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /boot.ipxe", b.chain)
	mux.HandleFunc("GET /boot/{mac}", b.script)
	mux.HandleFunc("GET /live/register.sh", b.registerScript)
	mux.Handle("GET /live/{release}/{path...}", b.Live)
}

func (b *Boot) chain(w http.ResponseWriter, r *http.Request) {
	render(w, chainScript, b)
}

func (b *Boot) script(w http.ResponseWriter, r *http.Request) {
	mac, err := net.ParseMAC(r.PathValue("mac"))
	if err != nil {
		http.Error(w, "invalid MAC", http.StatusBadRequest)
		return
	}
	release, ready := b.Live.Ready()
	data := struct {
		*Boot
		MAC     string
		Release string
		Kernel  string
		Initrd  string
	}{b, mac.String(), release, liveimage.Kernel, liveimage.Initramfs}

	_, err = b.Hosts.ByMAC(r.Context(), mac)
	switch {
	case errors.Is(err, inventory.ErrNotFound) && !ready:
		render(w, waitScript, data)
	case errors.Is(err, inventory.ErrNotFound):
		slog.Info("unknown machine booting live image to register", "mac", mac.String())
		render(w, liveScript, data)
	case err != nil:
		slog.Error("look up host", "mac", mac.String(), "err", err)
		render(w, localScript, data)
	case !ready:
		render(w, localScript, data)
	default:
		render(w, menuScript, data)
	}
}

func (b *Boot) registerScript(w http.ResponseWriter, r *http.Request) {
	render(w, registerScript, b)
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

const liveBoot = `kernel {{.BaseURL}}/live/{{.Release}}/{{.Kernel}} initrd=initramfs-linux.img archisobasedir=arch archiso_http_srv={{.BaseURL}}/live/{{.Release}}/ cms_verify=y ip=dhcp BOOTIF=01-${netX/mac:hexhyp} script={{.BaseURL}}/live/register.sh
initrd {{.BaseURL}}/live/{{.Release}}/{{.Initrd}}
boot`

var liveScript = template.Must(template.New("live").Parse("#!ipxe\n" + liveBoot + "\n"))

var waitScript = template.Must(template.New("wait").Parse(`#!ipxe
echo WireHaven is still downloading the live image. Retrying in 30 seconds.
sleep 30
chain {{.BaseURL}}/boot.ipxe
`))

var localScript = template.Must(template.New("local").Parse(`#!ipxe
exit
`))

var menuScript = template.Must(template.New("menu").Parse(`#!ipxe
menu WireHaven host {{.MAC}}
item local Boot from local disk
item live WireHaven live environment
choose --default local --timeout 5000 target || goto local
goto ${target}
:local
exit
:live
` + liveBoot + "\n"))

var registerScript = template.Must(template.New("register").Parse(`#!/bin/sh
set -eu
curl -fsSL --retry 5 -o /usr/local/bin/wirehaven-agent {{.BaseURL}}/dl/wirehaven-agent
chmod 0755 /usr/local/bin/wirehaven-agent
exec /usr/local/bin/wirehaven-agent register --server {{.BaseURL}}
`))
