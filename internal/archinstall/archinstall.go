// Package archinstall installs Arch Linux onto a host's disk from the live environment,
// following a plan from the server.
package archinstall

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ajmerr/wirehaven/internal/facts"
	"github.com/ajmerr/wirehaven/internal/plan"
)

const (
	target       = "/mnt"
	btrfsOptions = "noatime,compress=zstd:1"
)

var subvolumes = []struct{ name, mountpoint string }{
	{"@", "/"},
	{"@home", "/home"},
	{"@snapshots", "/.snapshots"},
	{"@log", "/var/log"},
	{"@pkg", "/var/cache/pacman/pkg"},
}

// Packages the disk layout and bootloader setup depend on, whatever the bundle.
var installerPackages = []string{"base", "btrfs-progs", "dosfstools", "limine", "snapper", "snap-pac", "sudo"}

// Progress receives step names and all command output.
type Progress interface {
	io.Writer
	Step(name string)
}

type installer struct {
	ctx  context.Context
	plan plan.Plan
	out  Progress

	disk, esp, root string
}

func Run(ctx context.Context, p plan.Plan, progress Progress) error {
	if p.Mode != plan.ModeFresh {
		return fmt.Errorf("unsupported install mode %q", p.Mode)
	}
	in := &installer{ctx: ctx, plan: p, out: progress}
	steps := []struct {
		name string
		run  func() error
	}{
		{"Checking the plan", in.checkPlan},
		{"Checking the target disk", in.findDisk},
		{"Partitioning the disk", in.partition},
		{"Creating Btrfs subvolumes", in.createSubvolumes},
		{"Preparing pacman", in.preparePacman},
		{"Installing packages", in.installPackages},
		{"Configuring the system", in.configure},
		{"Installing the bootloader", in.installBootloader},
		{"Setting up snapshots", in.setUpSnapshots},
		{"Finishing", in.finish},
	}
	for _, s := range steps {
		progress.Step(s.name)
		if err := s.run(); err != nil {
			return fmt.Errorf("%s: %w", s.name, err)
		}
	}
	return nil
}

// checkPlan rejects settings the installed system wouldn't accept before the disk is touched. The
// live environment ships the same timezone, locale and keymap data as the installed system.
func (in *installer) checkPlan() error {
	switch {
	case !timezoneExists("/", in.plan.Timezone):
		return fmt.Errorf("unknown timezone %q", in.plan.Timezone)
	case !localeListed("/", in.plan.Locale):
		return fmt.Errorf("unknown locale %q", in.plan.Locale)
	case !keymapExists("/", in.plan.Keymap):
		return fmt.Errorf("unknown keymap %q", in.plan.Keymap)
	}
	return nil
}

func timezoneExists(root, zone string) bool {
	fi, err := os.Stat(filepath.Join(root, "/usr/share/zoneinfo", zone))
	return err == nil && fi.Mode().IsRegular()
}

func localeListed(root, locale string) bool {
	b, err := os.ReadFile(filepath.Join(root, "/etc/locale.gen"))
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		if fields := strings.Fields(strings.TrimPrefix(line, "#")); len(fields) == 2 && fields[0] == locale {
			return true
		}
	}
	return false
}

func keymapExists(root, keymap string) bool {
	found := false
	filepath.WalkDir(filepath.Join(root, "/usr/share/kbd/keymaps"), func(path string, d os.DirEntry, err error) error {
		if err == nil && (d.Name() == keymap+".map.gz" || d.Name() == keymap+".map") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// findDisk locates the planned disk by serial, or by name when it has none, and refuses a
// disk whose size differs from what the admin saw.
func (in *installer) findDisk() error {
	host, err := facts.Collect()
	if err != nil {
		return err
	}
	want := in.plan.Disk
	for _, d := range host.Disks {
		if (want.Serial != "" && d.Serial != want.Serial) || (want.Serial == "" && d.Name != want.Name) {
			continue
		}
		if d.SizeBytes != want.SizeBytes {
			return fmt.Errorf("disk %s is %d bytes, not the %d bytes the deployment was queued for; refusing to erase it", d.Name, d.SizeBytes, want.SizeBytes)
		}
		in.disk = "/dev/" + d.Name
		in.esp, in.root = partitionPath(in.disk, 1), partitionPath(in.disk, 2)
		fmt.Fprintf(in.out, "Target disk: %s, serial %s\n", in.disk, cmp.Or(d.Serial, "none"))
		return nil
	}
	return fmt.Errorf("no disk matches %s (serial %q); refusing to erase any other disk", want.Name, want.Serial)
}

func partitionPath(disk string, n int) string {
	if last := disk[len(disk)-1]; last >= '0' && last <= '9' {
		return fmt.Sprintf("%sp%d", disk, n)
	}
	return fmt.Sprintf("%s%d", disk, n)
}

func (in *installer) partition() error {
	in.try("umount", "--recursive", target)
	return in.all(
		[]string{"wipefs", "--all", "--force", in.disk},
		[]string{"sgdisk", "--zap-all", in.disk},
		[]string{"sgdisk",
			"--new=1:0:+1G", "--typecode=1:ef00", "--change-name=1:EFI system partition",
			"--new=2:0:0", "--typecode=2:8304", "--change-name=2:WireHaven root",
			in.disk},
		[]string{"udevadm", "settle"},
		[]string{"mkfs.fat", "-F", "32", "-n", "EFI", in.esp},
		[]string{"mkfs.btrfs", "--force", "--label", "wirehaven", in.root},
	)
}

func (in *installer) createSubvolumes() error {
	if err := in.run("mount", in.root, target); err != nil {
		return err
	}
	for _, s := range subvolumes {
		if err := in.run("btrfs", "subvolume", "create", filepath.Join(target, s.name)); err != nil {
			return err
		}
	}
	if err := in.run("umount", target); err != nil {
		return err
	}
	return in.mountLayout()
}

func (in *installer) mountLayout() error {
	for _, s := range subvolumes {
		dir := filepath.Join(target, s.mountpoint)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := in.run("mount", "-o", "subvol="+s.name+","+btrfsOptions, in.root, dir); err != nil {
			return err
		}
	}
	boot := filepath.Join(target, "boot")
	if err := os.MkdirAll(boot, 0o755); err != nil {
		return err
	}
	return in.run("mount", "-o", "umask=0077", in.esp, boot)
}

func (in *installer) preparePacman() error {
	if err := os.WriteFile("/etc/pacman.d/mirrorlist", []byte(in.mirrorlist()), 0o644); err != nil {
		return err
	}
	// The live image's pacman-init.service waits for NTP time sync, which never arrives on a
	// network without internet access, so the keyring is initialized here instead.
	in.try("systemctl", "stop", "pacman-init.service")
	return in.all(
		[]string{"pacman-key", "--init"},
		[]string{"pacman-key", "--populate", "archlinux"},
		[]string{"pacman", "-Sy", "--needed", "--noconfirm", "archlinux-keyring"},
	)
}

func (in *installer) mirrorlist() string {
	var b strings.Builder
	for _, m := range in.plan.Mirrors {
		fmt.Fprintf(&b, "Server = %s\n", m)
	}
	return b.String()
}

func (in *installer) installPackages() error {
	packages := slices.Concat(installerPackages, in.plan.Packages)
	if ucode := microcode(); ucode != "" {
		packages = append(packages, ucode)
	}
	slices.Sort(packages)
	return in.run("pacstrap", slices.Concat([]string{"-K", target}, slices.Compact(packages))...)
}

func microcode() string {
	cpuinfo, _ := os.ReadFile("/proc/cpuinfo")
	switch {
	case strings.Contains(string(cpuinfo), "GenuineIntel"):
		return "intel-ucode"
	case strings.Contains(string(cpuinfo), "AuthenticAMD"):
		return "amd-ucode"
	}
	return ""
}

// genfstab records each subvolume's id as well as its name; the id changes when a
// snapshot is restored, so only the name is kept.
var subvolidOption = regexp.MustCompile(`subvolid=\d+,?`)

func (in *installer) configure() error {
	fstab, err := in.output("genfstab", "-U", target)
	if err != nil {
		return err
	}
	if err := in.writeFile("/etc/fstab", subvolidOption.ReplaceAllString(fstab, ""), 0o644); err != nil {
		return err
	}
	if err := in.writeFile("/etc/pacman.d/mirrorlist", in.mirrorlist(), 0o644); err != nil {
		return err
	}
	if err := in.setTimezone(); err != nil {
		return err
	}
	if err := in.setLocale(); err != nil {
		return err
	}
	if err := in.setKeymap(); err != nil {
		return err
	}
	if err := in.writeFile("/etc/hostname", in.plan.Hostname+"\n", 0o644); err != nil {
		return err
	}
	if err := in.createUsers(); err != nil {
		return err
	}
	for _, f := range in.plan.Files {
		if err := in.writeFile(f.Path, f.Content, os.FileMode(f.Mode)); err != nil {
			return err
		}
	}
	if len(in.plan.Services) > 0 {
		if err := in.chroot(slices.Concat([]string{"systemctl", "enable"}, in.plan.Services)...); err != nil {
			return err
		}
	}
	return in.chroot("mkinitcpio", "--allpresets")
}

func (in *installer) setTimezone() error {
	zone := "/usr/share/zoneinfo/" + in.plan.Timezone
	localtime := filepath.Join(target, "/etc/localtime")
	os.Remove(localtime)
	if err := os.Symlink(zone, localtime); err != nil {
		return err
	}
	return in.chroot("hwclock", "--systohc")
}

func (in *installer) setLocale() error {
	path := filepath.Join(target, "/etc/locale.gen")
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(b), "\n")
	found := false
	for i, line := range lines {
		if fields := strings.Fields(strings.TrimPrefix(line, "#")); len(fields) == 2 && fields[0] == in.plan.Locale {
			lines[i] = strings.Join(fields, " ")
			found = true
		}
	}
	if !found {
		return fmt.Errorf("unknown locale %q", in.plan.Locale)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		return err
	}
	if err := in.chroot("locale-gen"); err != nil {
		return err
	}
	return in.writeFile("/etc/locale.conf", "LANG="+in.plan.Locale+"\n", 0o644)
}

func (in *installer) setKeymap() error {
	if err := in.writeFile("/etc/vconsole.conf", "KEYMAP="+in.plan.Keymap+"\n", 0o644); err != nil {
		return err
	}
	return in.setX11Keymap()
}

// setX11Keymap gives graphical sessions the layout matching the console keymap, using the
// table localectl converts with. Keymaps the table doesn't list keep the default layout.
func (in *installer) setX11Keymap() error {
	table, err := os.ReadFile(filepath.Join(target, "/usr/share/systemd/kbd-model-map"))
	if err != nil {
		return err
	}
	for line := range strings.Lines(string(table)) {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != in.plan.Keymap {
			continue
		}
		var conf strings.Builder
		conf.WriteString("Section \"InputClass\"\n    Identifier \"system-keyboard\"\n    MatchIsKeyboard \"on\"\n")
		for i, option := range []string{"XkbLayout", "XkbModel", "XkbVariant", "XkbOptions"} {
			if v := f[i+1]; v != "-" {
				fmt.Fprintf(&conf, "    Option \"%s\" \"%s\"\n", option, v)
			}
		}
		conf.WriteString("EndSection\n")
		return in.writeFile("/etc/X11/xorg.conf.d/00-keyboard.conf", conf.String(), 0o644)
	}
	fmt.Fprintf(in.out, "No X11 layout matches keymap %s; graphical sessions use the default layout.\n", in.plan.Keymap)
	return nil
}

func (in *installer) createUsers() error {
	for _, u := range in.plan.Users {
		args := []string{"useradd", "--create-home", "--shell", "/bin/bash"}
		if u.Admin {
			args = append(args, "--groups", "wheel")
		}
		if err := in.chroot(append(args, u.Name)...); err != nil {
			return err
		}
		if err := in.runInput(u.Name+":"+u.PasswordHash+"\n", "arch-chroot", target, "chpasswd", "--encrypted"); err != nil {
			return err
		}
	}
	if err := in.writeFile("/etc/sudoers.d/10-wheel", "%wheel ALL=(ALL:ALL) ALL\n", 0o440); err != nil {
		return err
	}
	// Arch ships root with an empty password.
	return in.chroot("passwd", "--lock", "root")
}

const limineHook = `[Trigger]
Operation = Install
Operation = Upgrade
Type = Package
Target = limine

[Action]
Description = Deploying Limine to the EFI system partition
When = PostTransaction
Exec = /usr/bin/cp /usr/share/limine/BOOTX64.EFI /boot/EFI/BOOT/BOOTX64.EFI
`

// installBootloader puts Limine at the removable-media path only. No firmware boot entry is
// created, so network boot stays first and WireHaven's menu keeps control of reinstalls.
func (in *installer) installBootloader() error {
	efi, err := os.ReadFile(filepath.Join(target, "/usr/share/limine/BOOTX64.EFI"))
	if err != nil {
		return err
	}
	if err := in.writeFile("/boot/EFI/BOOT/BOOTX64.EFI", string(efi), 0o644); err != nil {
		return err
	}
	if err := in.writeFile("/etc/pacman.d/hooks/limine.hook", limineHook, 0o644); err != nil {
		return err
	}

	uuid, err := in.output("blkid", "--match-tag", "UUID", "--output", "value", in.root)
	if err != nil {
		return err
	}
	kernel := in.plan.Kernel
	cmdline := fmt.Sprintf("root=UUID=%s rootflags=subvol=@ rw", strings.TrimSpace(uuid))
	var conf strings.Builder
	conf.WriteString("timeout: 3\n")
	for _, image := range []struct{ title, initramfs string }{
		{"Arch Linux", "initramfs-" + kernel + ".img"},
		{"Arch Linux (fallback initramfs)", "initramfs-" + kernel + "-fallback.img"},
	} {
		if _, err := os.Stat(filepath.Join(target, "boot", image.initramfs)); err != nil {
			continue
		}
		fmt.Fprintf(&conf, "\n/%s\n    protocol: linux\n    path: boot():/vmlinuz-%s\n    cmdline: %s\n    module_path: boot():/%s\n",
			image.title, kernel, cmdline, image.initramfs)
	}
	return in.writeFile("/boot/limine.conf", conf.String(), 0o644)
}

// setUpSnapshots points snapper at the @snapshots subvolume instead of the nested subvolume
// it creates by default, so snapshots survive restoring @.
func (in *installer) setUpSnapshots() error {
	snapshots := filepath.Join(target, ".snapshots")
	if err := in.run("umount", snapshots); err != nil {
		return err
	}
	if err := os.Remove(snapshots); err != nil {
		return err
	}
	if err := in.all(
		[]string{"arch-chroot", target, "snapper", "--no-dbus", "--config", "root", "create-config", "/"},
		[]string{"btrfs", "subvolume", "delete", snapshots},
	); err != nil {
		return err
	}
	if err := os.Mkdir(snapshots, 0o750); err != nil {
		return err
	}
	if err := in.run("mount", "-o", "subvol=@snapshots,"+btrfsOptions, in.root, snapshots); err != nil {
		return err
	}
	if err := os.Chmod(snapshots, 0o750); err != nil {
		return err
	}

	config := filepath.Join(target, "/etc/snapper/configs/root")
	b, err := os.ReadFile(config)
	if err != nil {
		return err
	}
	// Snapshots come from pacman transactions and rollouts, not a timer.
	b = []byte(strings.Replace(string(b), `TIMELINE_CREATE="yes"`, `TIMELINE_CREATE="no"`, 1))
	if err := os.WriteFile(config, b, 0o640); err != nil {
		return err
	}
	return in.chroot("systemctl", "enable", "snapper-cleanup.timer")
}

func (in *installer) finish() error {
	return in.run("umount", "--recursive", target)
}

func (in *installer) writeFile(path, content string, mode os.FileMode) error {
	full := filepath.Join(target, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(content), mode)
}

func (in *installer) chroot(args ...string) error {
	return in.run("arch-chroot", append([]string{target}, args...)...)
}

func (in *installer) all(commands ...[]string) error {
	for _, c := range commands {
		if err := in.run(c[0], c[1:]...); err != nil {
			return err
		}
	}
	return nil
}

func (in *installer) run(name string, args ...string) error {
	return in.runInput("", name, args...)
}

// try runs a command whose failure doesn't matter.
func (in *installer) try(name string, args ...string) {
	exec.CommandContext(in.ctx, name, args...).Run()
}

func (in *installer) runInput(stdin, name string, args ...string) error {
	fmt.Fprintf(in.out, "$ %s %s\n", name, strings.Join(args, " "))
	cmd := exec.CommandContext(in.ctx, name, args...)
	cmd.Stdout, cmd.Stderr = in.out, in.out
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func (in *installer) output(name string, args ...string) (string, error) {
	fmt.Fprintf(in.out, "$ %s %s\n", name, strings.Join(args, " "))
	cmd := exec.CommandContext(in.ctx, name, args...)
	cmd.Stderr = in.out
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return string(out), nil
}
