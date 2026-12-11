package deploy

import "github.com/ajmerr/wirehaven/internal/plan"

type bundle struct {
	Kernel   string
	Packages []string
	Services []string
	Files    []plan.File
}

// plasma is the only bundle until bundles can be defined in WireHaven.
var plasma = bundle{
	Kernel: "linux",
	Packages: []string{
		"linux", "linux-firmware",
		"networkmanager", "openssh", "zram-generator", "nano", "man-db",
		"plasma-desktop", "sddm", "sddm-kcm", "plasma-nm", "plasma-pa", "kscreen", "powerdevil",
		"breeze-gtk", "kde-gtk-config", "xdg-desktop-portal-kde", "konsole", "dolphin", "firefox",
		"pipewire", "pipewire-pulse", "pipewire-alsa", "wireplumber",
		"noto-fonts", "noto-fonts-emoji",
	},
	Services: []string{"NetworkManager", "sshd", "sddm", "systemd-timesyncd", "fstrim.timer"},
	Files: []plan.File{
		// The greeter runs on KWin, so the install needs no X server.
		{Path: "/etc/sddm.conf.d/10-plasma.conf", Mode: 0o644, Content: `[General]
DisplayServer=wayland
GreeterEnvironment=QT_WAYLAND_SHELL_INTEGRATION=layer-shell

[Theme]
Current=breeze

[Wayland]
CompositorCommand=kwin_wayland --drm --no-lockscreen --no-global-shortcuts --locale1
`},
		{Path: "/etc/systemd/zram-generator.conf", Mode: 0o644, Content: `[zram0]
zram-size = min(ram / 2, 8192)
compression-algorithm = zstd
`},
	},
}

func (s *Service) buildPlan(d Deployment) plan.Plan {
	return plan.Plan{
		DeploymentID: d.ID,
		OS:           plan.OSArch,
		Mode:         d.spec.Mode,
		Hostname:     d.spec.Hostname,
		Disk:         d.spec.Disk,
		Timezone:     d.spec.Timezone,
		Locale:       d.spec.Locale,
		Keymap:       d.spec.Keymap,
		Users:        []plan.User{d.spec.User},
		Mirrors:      s.mirrors,
		Kernel:       plasma.Kernel,
		Packages:     plasma.Packages,
		Services:     plasma.Services,
		Files:        plasma.Files,
	}
}
