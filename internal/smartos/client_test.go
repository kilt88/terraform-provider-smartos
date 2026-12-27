package smartos_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
	"github.com/kilt88/terraform-provider-smartos/internal/smartos/smartostest"
)

const imageUUID = "5417ab20-3156-11ea-8b19-2b66f5e7a439"

func ptr[T any](v T) *T { return &v }

func newClient() (*smartos.Client, *smartostest.Runner) {
	fake := smartostest.New("gz1")
	fake.AddAvailableImage("gz1", smartostest.Image{UUID: imageUUID, Name: "base-64-lts", Version: "24.4.1"})
	return &smartos.Client{Runner: fake}, fake
}

func TestMachineLifecycle(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()

	id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{
		Alias:            ptr("web"),
		Brand:            "joyent",
		ImageUUID:        ptr(imageUUID),
		CustomerMetadata: map[string]string{"a": "1", "terraform:ready": "yes"},
		NICs:             []smartos.NIC{{Interface: "net0", NICTag: "admin", IPs: []string{"10.0.0.5/24"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !smartos.ValidUUID(id) {
		t.Fatalf("CreateMachine returned %q", id)
	}
	if fake.Nodes["gz1"].Installed[imageUUID].Name != "base-64-lts" {
		t.Error("image was not imported before create")
	}

	m, err := c.GetMachine(ctx, "gz1", id)
	if err != nil {
		t.Fatal(err)
	}
	if *m.Alias != "web" || m.PrimaryIP() != "10.0.0.5" {
		t.Errorf("got alias %q, primary IP %q", *m.Alias, m.PrimaryIP())
	}
	customer, tf := smartos.SplitMetadata(m.CustomerMetadata)
	if customer["a"] != "1" || tf["ready"] != "yes" || len(customer) != 1 {
		t.Errorf("SplitMetadata = %v, %v", customer, tf)
	}

	err = c.UpdateMachine(ctx, "gz1", id, smartos.MachineUpdate{
		Alias:                  ptr("web2"),
		SetCustomerMetadata:    map[string]string{"b": "2"},
		RemoveCustomerMetadata: []string{"a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	m, _ = c.GetMachine(ctx, "gz1", id)
	if *m.Alias != "web2" || m.CustomerMetadata["b"] != "2" || m.CustomerMetadata["a"] != "" {
		t.Errorf("after update: %+v", m)
	}

	if err := c.DeleteMachine(ctx, "gz1", id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetMachine(ctx, "gz1", id); !errors.Is(err, smartos.ErrNotFound) {
		t.Errorf("GetMachine after delete: %v, want ErrNotFound", err)
	}
	if err := c.DeleteMachine(ctx, "gz1", id); err != nil {
		t.Errorf("deleting a deleted VM: %v", err)
	}
}

func TestCreateAssignsDistinctMACs(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	macs := map[string]bool{}
	for range 20 {
		id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{
			Brand: "joyent", ImageUUID: ptr(imageUUID),
			NICs: []smartos.NIC{{Interface: "net0", NICTag: "admin", IPs: []string{"dhcp"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		mac := fake.VM("gz1", id)["nics"].([]any)[0].(map[string]any)["mac"].(string)
		hw, err := net.ParseMAC(mac)
		if err != nil || hw[0]&0x03 != 0x02 {
			t.Errorf("MAC %q is not locally administered unicast", mac)
		}
		if macs[mac] {
			t.Errorf("MAC %s assigned twice", mac)
		}
		macs[mac] = true
	}

	// A MAC given by the caller is kept.
	id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{
		Brand: "joyent", ImageUUID: ptr(imageUUID),
		NICs: []smartos.NIC{{Interface: "net0", NICTag: "admin", IPs: []string{"dhcp"}, MAC: "02:00:00:00:00:01"}},
	})
	if err != nil || fake.VM("gz1", id)["nics"].([]any)[0].(map[string]any)["mac"] != "02:00:00:00:00:01" {
		t.Errorf("caller's MAC not kept: %v", err)
	}
}

func TestCreateNeedsImageForZones(t *testing.T) {
	c, _ := newClient()
	_, err := c.CreateMachine(context.Background(), "gz1", smartos.Machine{Brand: "lx"})
	if err == nil || !strings.Contains(err.Error(), "image_uuid") {
		t.Errorf("err = %v", err)
	}
}

func TestCreateLXTakesKernelVersionFromImage(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	fake.AddAvailableImage("gz1", smartostest.Image{UUID: "c5155873-e959-4dab-86a6-b8b5c69b082c", Name: "debian-12", Version: "1", KernelVersion: "5.10.0"})
	fake.AddAvailableImage("gz1", smartostest.Image{UUID: "11111111-2222-3333-4444-555555555555", Name: "untagged", Version: "1"})

	id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{Brand: "lx", ImageUUID: ptr("c5155873-e959-4dab-86a6-b8b5c69b082c")})
	if err != nil {
		t.Fatal(err)
	}
	if kv := fake.VM("gz1", id)["kernel_version"]; kv != "5.10.0" {
		t.Errorf("kernel_version = %v, want the image's 5.10.0", kv)
	}

	id, err = c.CreateMachine(ctx, "gz1", smartos.Machine{Brand: "lx", ImageUUID: ptr("c5155873-e959-4dab-86a6-b8b5c69b082c"), KernelVersion: ptr("4.4")})
	if err != nil || fake.VM("gz1", id)["kernel_version"] != "4.4" {
		t.Errorf("explicit kernel_version: %v, %v", fake.VM("gz1", id), err)
	}

	_, err = c.CreateMachine(ctx, "gz1", smartos.Machine{Brand: "lx", ImageUUID: ptr("11111111-2222-3333-4444-555555555555")})
	if err == nil || !strings.Contains(err.Error(), "set kernel_version") {
		t.Errorf("image without the tag: %v", err)
	}
}

func TestCreateFailureReportsLeftoverVM(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	// vmadm fails after the VM was configured: simulate by creating it,
	// then making the create command itself report failure.
	wrapped := &failAfter{Runner: fake, prefix: "vmadm create"}
	c.Runner = wrapped
	id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{Brand: "joyent", ImageUUID: ptr(imageUUID), Alias: ptr("x")})
	if err == nil {
		t.Fatal("expected an error")
	}
	if id == "" || fake.VM("gz1", id) == nil {
		t.Errorf("CreateMachine returned id %q for a VM that exists", id)
	}

	fake.Fail["vmadm create"] = "boom"
	id, err = c.CreateMachine(ctx, "gz1", smartos.Machine{Brand: "joyent", ImageUUID: ptr(imageUUID)})
	if err == nil || id != "" {
		t.Errorf("clean failure: id %q, err %v", id, err)
	}
}

// failAfter runs the command, then reports failure for commands with prefix.
type failAfter struct {
	*smartostest.Runner
	prefix string
}

func (f *failAfter) Run(ctx context.Context, node, cmd string, stdin []byte) ([]byte, []byte, error) {
	out, errOut, err := f.Runner.Run(ctx, node, cmd, stdin)
	if err == nil && strings.HasPrefix(cmd, f.prefix) {
		return out, errOut, &smartos.ExitError{Command: cmd, Status: 1, Stderr: "provisioning timed out"}
	}
	return out, errOut, err
}

func TestFindImage(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()

	img, err := c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "base-64-lts", Version: "24.4.1"})
	if err != nil || img.UUID != imageUUID {
		t.Fatalf("FindImage = %+v, %v", img, err)
	}
	if _, ok := fake.Nodes["gz1"].Installed[imageUUID]; ok {
		t.Error("FindImage imported the image")
	}
	if _, err := c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "nope", Version: "1"}); !errors.Is(err, smartos.ErrNotFound) {
		t.Errorf("missing image: %v", err)
	}
}

func TestFindImageQuotesArguments(t *testing.T) {
	c, fake := newClient()
	_, _ = c.FindImage(context.Background(), "gz1", smartos.ImageQuery{Name: "x'; rm -rf / #", Version: "1", Type: "zvol'x"})
	cmd := fake.Commands[0]
	if !strings.Contains(cmd, `'name=x'"'"'; rm -rf / #'`) || !strings.Contains(cmd, `'type=zvol'"'"'x'`) {
		t.Errorf("command not quoted: %s", cmd)
	}
}

func TestFindImageMostRecent(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	img := func(id, version, typ, published string) smartostest.Image {
		return smartostest.Image{UUID: id, Name: "debian-12", Version: version, Type: typ, PublishedAt: published}
	}
	const (
		lxOld   = "00000000-0000-4000-8000-000000000001"
		lxNew   = "00000000-0000-4000-8000-000000000002"
		zvolOld = "00000000-0000-4000-8000-000000000003"
		zvolNew = "00000000-0000-4000-8000-000000000004"
	)
	fake.AddAvailableImage("gz1", img(lxOld, "20250120", "lx-dataset", "2025-01-20T19:39:12Z"))
	fake.AddAvailableImage("gz1", img(lxNew, "20250407", "lx-dataset", "2025-04-07T15:38:28.5Z"))
	fake.AddAvailableImage("gz1", img(zvolOld, "20260121", "zvol", "2026-01-21T14:17:23Z"))
	fake.AddAvailableImage("gz1", img(zvolNew, "20260430", "zvol", "2026-04-30T20:03:46Z"))
	// An older image installed: the newer one offered still wins.
	fake.Nodes["gz1"].Installed[zvolOld] = img(zvolOld, "20260121", "zvol", "2026-01-21T14:17:23Z")

	for _, tc := range []struct{ typ, want string }{{"lx-dataset", lxNew}, {"zvol", zvolNew}} {
		got, err := c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "debian-12", Type: tc.typ, MostRecent: true})
		if err != nil || got.UUID != tc.want || got.Type != tc.typ {
			t.Errorf("most recent %s = %+v, %v; want %s", tc.typ, got, err, tc.want)
		}
	}
	if _, err := c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "debian-12", MostRecent: true}); err == nil ||
		!strings.Contains(err.Error(), "several types (lx-dataset, zvol)") {
		t.Errorf("no type, mixed types: %v", err)
	}
	// An exact version needs no type when only one type has it.
	if got, err := c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "debian-12", Version: "20250407"}); err != nil || got.UUID != lxNew {
		t.Errorf("exact = %+v, %v", got, err)
	}
	// Exact lookups stop at installed images; most recent always asks the sources.
	fake.Commands = nil
	_, _ = c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "debian-12", Version: "20260121"})
	if len(fake.Commands) != 1 {
		t.Errorf("exact lookup of an installed image ran %q", fake.Commands)
	}
	if _, err := c.FindImage(ctx, "gz1", smartos.ImageQuery{Name: "nope", MostRecent: true}); !errors.Is(err, smartos.ErrNotFound) {
		t.Errorf("missing image: %v", err)
	}
	if _, ok := fake.Nodes["gz1"].Installed[zvolNew]; ok {
		t.Error("FindImage imported the image")
	}
}

func TestRejectsInvalidUUIDs(t *testing.T) {
	c, fake := newClient()
	ctx := context.Background()
	bad := "x; reboot"
	if _, err := c.GetMachine(ctx, "gz1", bad); err == nil {
		t.Error("GetMachine accepted an invalid UUID")
	}
	if err := c.DeleteMachine(ctx, "gz1", bad); err == nil {
		t.Error("DeleteMachine accepted an invalid UUID")
	}
	if err := c.EnsureImage(ctx, "gz1", bad); err == nil {
		t.Error("EnsureImage accepted an invalid UUID")
	}
	if len(fake.Commands) != 0 {
		t.Errorf("commands ran: %v", fake.Commands)
	}
}

func TestPrimaryIP(t *testing.T) {
	cases := []struct {
		nics []smartos.NIC
		want string
	}{
		{nil, ""},
		{[]smartos.NIC{{IPs: []string{"10.0.0.1/24"}}}, "10.0.0.1"},
		{[]smartos.NIC{{IP: "10.0.0.1"}, {IP: "10.0.0.2", Primary: ptr(true)}}, "10.0.0.2"},
		{[]smartos.NIC{{IPs: []string{"dhcp"}}}, ""},
	}
	for _, tc := range cases {
		m := smartos.Machine{NICs: tc.nics}
		if got := m.PrimaryIP(); got != tc.want {
			t.Errorf("PrimaryIP(%+v) = %q, want %q", tc.nics, got, tc.want)
		}
	}
}

func TestHVMModelsAndNoCloudDisk(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	const img = "95766d4b-a225-4755-b630-1eae6b34b447"
	fake.AddAvailableImage("gz1", smartostest.Image{
		UUID: img, Name: "alpine-3.23-nocloud", Version: "20260501",
		DiskDriver: "ide", NICDriver: "e1000", Bootrom: "uefi", NoCloud: true,
	})
	id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{
		Brand: "bhyve",
		Disks: []smartos.Disk{{Boot: ptr(true), ImageUUID: ptr(img)}, {Size: ptr(int64(1024))}},
		NICs:  []smartos.NIC{{Interface: "net0", NICTag: "admin", IPs: []string{"dhcp"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := fake.VM("gz1", id)
	if n := len(raw["disks"].([]any)); n != 3 {
		t.Fatalf("vmadm should hold 2 disks plus CIDATA, has %d", n)
	}
	m, err := c.GetMachine(ctx, "gz1", id)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Disks) != 2 {
		t.Fatalf("GetMachine should hide the CIDATA disk, got %d disks", len(m.Disks))
	}
	for i, d := range m.Disks {
		if d.Model == nil || *d.Model != "ide" {
			t.Errorf("disk %d model %v, want the image's disk_driver ide", i, d.Model)
		}
	}
	if m.NICs[0].Model == nil || *m.NICs[0].Model != "e1000" {
		t.Errorf("NIC model %v, want the image's nic_driver e1000", m.NICs[0].Model)
	}
	if m.Bootrom == nil || *m.Bootrom != "uefi" {
		t.Errorf("bootrom %v, want uefi from the image", m.Bootrom)
	}
}

// TestRebootFallsBackToStopStart covers zones whose reboot command vmadm
// cannot use (Void Linux): vmadm reboot times out with the zone never
// restarted, so the client stops and starts it instead.
func TestRebootFallsBackToStopStart(t *testing.T) {
	ctx := context.Background()
	c, fake := newClient()
	id, err := c.CreateMachine(ctx, "gz1", smartos.Machine{Brand: "joyent", ImageUUID: ptr(imageUUID)})
	if err != nil {
		t.Fatal(err)
	}

	fake.Fail["vmadm reboot"] = "timed out waiting for zone to reboot"
	rebooted, err := c.RebootMachine(ctx, "gz1", id)
	if err != nil || !rebooted {
		t.Fatalf("RebootMachine = %v, %v", rebooted, err)
	}
	if fake.Stops[id] != 1 || fake.VM("gz1", id)["state"] != "running" {
		t.Errorf("not stopped and started: %d stops, state %v", fake.Stops[id], fake.VM("gz1", id)["state"])
	}
}
