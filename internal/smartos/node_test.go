package smartos_test

import (
	"context"
	"strings"
	"testing"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

func TestHypervisor(t *testing.T) {
	for _, tc := range []struct{ manufacturer, product, want string }{
		{"QEMU", "Standard PC (Q35 + ICH9, 2009)", "QEMU/KVM"},
		{"VMware, Inc.", "VMware Virtual Platform", "VMware"},
		{"innotek GmbH", "VirtualBox", "VirtualBox"},
		{"Microsoft Corporation", "Virtual Machine", "Hyper-V"},
		{"Xen", "HVM domU", "Xen"},
		{"BHYVE", "BHYVE", "bhyve"},
		{"Supermicro", "Super Server", ""},
		{"Dell Inc.", "PowerEdge R640", ""},
		{"Microsoft Corporation", "Surface Pro", ""},
	} {
		got := smartos.NodeInfo{Manufacturer: tc.manufacturer, Product: tc.product}.Hypervisor()
		if got != tc.want {
			t.Errorf("%s / %s: got %q, want %q", tc.manufacturer, tc.product, got, tc.want)
		}
	}
}

func TestNodeInfoIsCached(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	fake.Nodes["gz1"].Sysinfo = map[string]any{"Manufacturer": "QEMU", "Product": "Standard PC"}
	for range 3 {
		info, err := c.NodeInfo(ctx, "gz1")
		if err != nil {
			t.Fatal(err)
		}
		if info.Hypervisor() != "QEMU/KVM" {
			t.Fatalf("got %+v", info)
		}
	}
	n := 0
	for _, cmd := range fake.Commands {
		if strings.HasSuffix(cmd, ": sysinfo") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("sysinfo ran %d times, want 1", n)
	}
}

func TestImageName(t *testing.T) {
	ctx := context.Background()
	c, _ := newClient()
	name, err := c.ImageName(ctx, "gz1", imageUUID)
	if err != nil || name != "base-64-lts" {
		t.Fatalf("got %q, %v", name, err)
	}
	if _, err := c.ImageName(ctx, "gz1", "00000000-0000-0000-0000-000000000000"); err == nil {
		t.Error("unknown image: want an error")
	}
	if _, err := c.ImageName(ctx, "gz1", "x; reboot"); err == nil {
		t.Error("invalid UUID: want an error")
	}
}
