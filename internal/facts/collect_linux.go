package facts

import (
	"bufio"
	"bytes"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const secureBootVar = "/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c"

var gpuVendors = map[string]string{
	"0x10de": "NVIDIA",
	"0x1002": "AMD",
	"0x8086": "Intel",
	"0x1af4": "Virtio",
	"0x1234": "QEMU",
}

var virtualDiskPrefixes = []string{"loop", "ram", "zram", "sr", "fd", "dm-"}

func Collect() (Host, error) {
	h := Host{
		SystemUUID:  readTrimmed("/sys/class/dmi/id/product_uuid"),
		Vendor:      readTrimmed("/sys/class/dmi/id/sys_vendor"),
		Product:     readTrimmed("/sys/class/dmi/id/product_name"),
		Serial:      readTrimmed("/sys/class/dmi/id/product_serial"),
		Firmware:    firmware(),
		GPUs:        gpus(),
		Disks:       disks(),
		NICs:        nics(),
		MemoryBytes: memoryBytes(),
	}
	cpu, err := cpuInfo()
	if err != nil {
		return Host{}, err
	}
	h.CPU = cpu

	h.BootMAC = bootMACFromCmdline()
	if h.BootMAC == "" && len(h.NICs) > 0 {
		h.BootMAC = h.NICs[0].MAC
	}
	if h.BootMAC == "" {
		return Host{}, errors.New("no network interface to identify this host by")
	}
	return h, nil
}

func readTrimmed(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func firmware() Firmware {
	_, err := os.Stat("/sys/firmware/efi")
	f := Firmware{UEFI: err == nil}
	// efivarfs prefixes the variable's value with 4 bytes of attributes.
	if v, err := os.ReadFile(secureBootVar); err == nil && len(v) == 5 {
		f.SecureBoot = v[4] == 1
	}
	return f
}

func cpuInfo() (CPU, error) {
	f, err := os.Open("/proc/cpuinfo")
	if err != nil {
		return CPU{}, err
	}
	defer f.Close()

	var c CPU
	s := bufio.NewScanner(f)
	for s.Scan() {
		key, value, ok := strings.Cut(s.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(key) {
		case "processor":
			c.Threads++
		case "model name":
			if c.Model == "" {
				c.Model = strings.TrimSpace(value)
			}
		}
	}
	return c, s.Err()
}

func memoryBytes() uint64 {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0
	}
	for line := range strings.Lines(string(b)) {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == "MemTotal:" {
			kib, _ := strconv.ParseUint(fields[1], 10, 64)
			return kib * 1024
		}
	}
	return 0
}

func gpus() []PCIDevice {
	devices, _ := filepath.Glob("/sys/bus/pci/devices/*")
	var out []PCIDevice
	for _, dev := range devices {
		if !strings.HasPrefix(readTrimmed(filepath.Join(dev, "class")), "0x03") {
			continue
		}
		vendor := readTrimmed(filepath.Join(dev, "vendor"))
		out = append(out, PCIDevice{
			Address:  filepath.Base(dev),
			VendorID: vendor,
			DeviceID: readTrimmed(filepath.Join(dev, "device")),
			Vendor:   gpuVendors[vendor],
		})
	}
	return out
}

func disks() []Disk {
	entries, _ := os.ReadDir("/sys/block")
	var out []Disk
	for _, e := range entries {
		name := e.Name()
		if slices.ContainsFunc(virtualDiskPrefixes, func(p string) bool { return strings.HasPrefix(name, p) }) {
			continue
		}
		dir := filepath.Join("/sys/block", name)
		sectors, _ := strconv.ParseUint(readTrimmed(filepath.Join(dir, "size")), 10, 64)
		out = append(out, Disk{
			Name:       name,
			Model:      readTrimmed(filepath.Join(dir, "device/model")),
			Serial:     diskSerial(dir),
			SizeBytes:  sectors * 512,
			Rotational: readTrimmed(filepath.Join(dir, "queue/rotational")) == "1",
			Removable:  readTrimmed(filepath.Join(dir, "removable")) == "1",
		})
	}
	return out
}

func diskSerial(dir string) string {
	for _, f := range []string{"device/serial", "serial"} {
		if s := readTrimmed(filepath.Join(dir, f)); s != "" {
			return s
		}
	}
	// SCSI VPD page 0x80: 4-byte header, then the unit serial number.
	if b, err := os.ReadFile(filepath.Join(dir, "device/vpd_pg80")); err == nil && len(b) > 4 {
		return string(bytes.TrimSpace(b[4:]))
	}
	return readTrimmed(filepath.Join(dir, "device/wwid"))
}

func nics() []NIC {
	entries, _ := os.ReadDir("/sys/class/net")
	var out []NIC
	for _, e := range entries {
		dir := filepath.Join("/sys/class/net", e.Name())
		if _, err := os.Stat(filepath.Join(dir, "device")); err != nil {
			continue
		}
		speed, _ := strconv.Atoi(readTrimmed(filepath.Join(dir, "speed")))
		out = append(out, NIC{
			Name:      e.Name(),
			MAC:       readTrimmed(filepath.Join(dir, "address")),
			SpeedMbps: max(speed, 0),
		})
	}
	return out
}

// bootMACFromCmdline reads the MAC that iPXE booted from, passed as BOOTIF=01-aa-bb-cc-dd-ee-ff.
func bootMACFromCmdline() string {
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return ""
	}
	for _, arg := range strings.Fields(string(cmdline)) {
		v, ok := strings.CutPrefix(arg, "BOOTIF=01-")
		if !ok {
			continue
		}
		mac, err := net.ParseMAC(strings.ReplaceAll(v, "-", ":"))
		if err == nil {
			return mac.String()
		}
	}
	return ""
}
