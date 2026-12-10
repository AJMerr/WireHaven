// Package facts describes a host's hardware and identity as its agent reports them.
package facts

type Host struct {
	BootMAC     string      `json:"boot_mac"`
	SystemUUID  string      `json:"system_uuid,omitempty"`
	Vendor      string      `json:"vendor,omitempty"`
	Product     string      `json:"product,omitempty"`
	Serial      string      `json:"serial,omitempty"`
	Firmware    Firmware    `json:"firmware"`
	CPU         CPU         `json:"cpu"`
	MemoryBytes uint64      `json:"memory_bytes"`
	GPUs        []PCIDevice `json:"gpus"`
	Disks       []Disk      `json:"disks"`
	NICs        []NIC       `json:"nics"`
}

type Firmware struct {
	UEFI       bool `json:"uefi"`
	SecureBoot bool `json:"secure_boot"`
}

type CPU struct {
	Model   string `json:"model"`
	Threads int    `json:"threads"`
}

type PCIDevice struct {
	Address  string `json:"address"`
	VendorID string `json:"vendor_id"`
	DeviceID string `json:"device_id"`
	Vendor   string `json:"vendor,omitempty"`
}

type Disk struct {
	Name       string `json:"name"`
	Model      string `json:"model,omitempty"`
	Serial     string `json:"serial,omitempty"`
	SizeBytes  uint64 `json:"size_bytes"`
	Rotational bool   `json:"rotational"`
	Removable  bool   `json:"removable"`
}

type NIC struct {
	Name      string `json:"name"`
	MAC       string `json:"mac"`
	SpeedMbps int    `json:"speed_mbps,omitempty"`
}
