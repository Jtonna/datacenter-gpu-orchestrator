package config

import "testing"

// host_device_first (release 0.1.13): off by default (the host's device is
// named last); the setting and the profile field each ask for the old order.
func TestHostDeviceFirst(t *testing.T) {
	llama := "  p:\n    model: m.gguf\n    ctx: 4096\n"
	c := mustParse(t, prof(llama))
	if c.Defaults.HostDeviceFirst || c.Profiles["p"].HostDeviceFirst {
		t.Fatalf("default: setting %v profile %v", c.Defaults.HostDeviceFirst, c.Profiles["p"].HostDeviceFirst)
	}
	c = mustParse(t, prof(llama+"    host_device_first: true\n")+"defaults: {host_device_first: true}\n")
	if !c.Defaults.HostDeviceFirst || !c.Profiles["p"].HostDeviceFirst {
		t.Fatalf("set: setting %v profile %v", c.Defaults.HostDeviceFirst, c.Profiles["p"].HostDeviceFirst)
	}
}
