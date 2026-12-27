package provider

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
	"github.com/kilt88/terraform-provider-smartos/internal/smartos/smartostest"
)

// These tests drive the provider through a real CLI against an in-memory
// SmartOS (smartostest). They use OpenTofu when no CLI is chosen: set
// TF_ACC_TERRAFORM_PATH to a terraform binary to run them under Terraform.
func TestMain(m *testing.M) {
	if os.Getenv("TF_ACC_TERRAFORM_PATH") == "" {
		if tofu, err := exec.LookPath("tofu"); err == nil {
			os.Setenv("TF_ACC_TERRAFORM_PATH", tofu)
		}
	}
	if os.Getenv("TF_ACC_PROVIDER_HOST") == "" && strings.HasSuffix(os.Getenv("TF_ACC_TERRAFORM_PATH"), "tofu") {
		os.Setenv("TF_ACC_PROVIDER_HOST", "registry.opentofu.org")
	}
	os.Exit(m.Run())
}

const (
	zoneImage = "5417ab20-3156-11ea-8b19-2b66f5e7a439"
	hvmImage  = "3e8e0d1a-7a5b-4c4e-9a0d-6d0d0a6f7a1b"
	lxImage   = "c5155873-e959-4dab-86a6-b8b5c69b082c"
)

func newFake() *smartostest.Runner {
	f := smartostest.New("gz1")
	f.AddAvailableImage("gz1", smartostest.Image{UUID: zoneImage, Name: "base-64-lts", Version: "24.4.1"})
	f.AddAvailableImage("gz1", smartostest.Image{UUID: hvmImage, Name: "ubuntu-24.04", Version: "20250101"})
	f.AddAvailableImage("gz1", smartostest.Image{UUID: lxImage, Name: "debian-12", Version: "20250407", KernelVersion: "5.10.0"})
	return f
}

func factories(r smartos.Runner) map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"smartos": providerserver.NewProtocol6WithError(NewWithRunner("test", func(smartos.SSHConfig) (smartos.Runner, error) {
			return r, nil
		})()),
	}
}

const providerBlock = `
provider "smartos" {
  hosts                    = { gz1 = "192.0.2.10" }
  insecure_ignore_host_key = true
  password                 = "unused"
}
`

func zoneConfig(alias, metadata, ip string, quota int) string {
	return providerBlock + fmt.Sprintf(`
data "smartos_image" "base" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "24.4.1"
}

resource "smartos_machine" "web" {
  node_name         = "gz1"
  alias             = %q
  brand             = "joyent"
  image_uuid        = data.smartos_image.base.id
  quota             = %d
  customer_metadata = { %s }
  resolvers         = ["1.1.1.1"]
  nics = [{
    interface = "net0"
    nic_tag   = "admin"
    ips       = [%q]
    gateways  = ["10.0.0.1"]
  }]
}
`, alias, quota, metadata, ip)
}

func TestMachineZoneLifecycle(t *testing.T) {
	fake := newFake()
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	var vmID string
	captureID := func(s *terraform.State) error {
		vmID = s.RootModule().Resources["smartos_machine.web"].Primary.Attributes["uuid"]
		return nil
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			{
				Config: zoneConfig("web", `user-script = "true"`, "10.0.0.5/24", 20),
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.web", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("primary_ip"), knownvalue.StringExact("10.0.0.5")),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("autoboot"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("max_physical_memory"), knownvalue.Int64Exact(256)),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("nics").AtSliceIndex(0).AtMapKey("mac"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("nics").AtSliceIndex(0).AtMapKey("primary"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("disks"), knownvalue.Null()),
				},
				Check: captureID,
			},
			// In-place update: alias, quota, metadata add/change/remove.
			{
				Config: zoneConfig("web-renamed", `role = "web"`, "10.0.0.5/24", 30),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.web", plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.web", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("customer_metadata"), knownvalue.MapExact(map[string]knownvalue.Check{
						"role": knownvalue.StringExact("web"),
					})),
				},
				Check: func(*terraform.State) error {
					vm := fake.VM("gz1", vmID)
					md := vm["customer_metadata"].(map[string]any)
					if vm["alias"] != "web-renamed" || vm["quota"] != 30.0 || md["role"] != "web" || md["user-script"] != nil {
						return fmt.Errorf("VM not updated: %v", vm)
					}
					return nil
				},
			},
			// Import gives back the same state.
			{
				ResourceName:      "smartos_machine.web",
				ImportState:       true,
				ImportStateVerify: true,
			},
			// Changes made outside Terraform are detected and reverted, and
			// guest-published metadata shows up without causing a diff.
			{
				PreConfig: func() {
					fake.SetVM("gz1", vmID, map[string]any{
						"alias":             "tampered",
						"customer_metadata": map[string]any{"role": "web", "terraform:ready": "yes"},
					})
				},
				Config: zoneConfig("web-renamed", `role = "web"`, "10.0.0.5/24", 30),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.web", plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.web", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("alias"), knownvalue.StringExact("web-renamed")),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("metadata"), knownvalue.MapExact(map[string]knownvalue.Check{
						"ready": knownvalue.StringExact("yes"),
					})),
				},
			},
			// Changing a NIC updates it in place and reboots the zone, which
			// picks up NIC changes only when it restarts.
			{
				Config: zoneConfig("web-renamed", `role = "web"`, "10.0.0.6/24", 30),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.web", plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.web", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.web", tfjsonpath.New("primary_ip"), knownvalue.StringExact("10.0.0.6")),
				},
				Check: func(*terraform.State) error {
					if n := fake.Reboots[vmID]; n != 1 {
						return fmt.Errorf("zone rebooted %d times, want 1", n)
					}
					return nil
				},
			},
			// A VM deleted outside Terraform is planned for re-creation.
			{
				PreConfig: func() { fake.DeleteVM("gz1", vmID) },
				Config:    zoneConfig("web-renamed", `role = "web"`, "10.0.0.6/24", 30),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.web", plancheck.ResourceActionCreate)},
				},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if n := len(fake.Nodes["gz1"].VMs); n != 0 {
				return fmt.Errorf("%d VMs left after destroy", n)
			}
			return nil
		},
	})
}

func TestMachineHVMDisks(t *testing.T) {
	fake := newFake()
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{{
			Config: providerBlock + fmt.Sprintf(`
resource "smartos_machine" "vm" {
  node_name = "gz1"
  alias     = "ubuntu"
  brand     = "bhyve"
  ram       = 2048
  vcpus     = 2
  disks = [
    { boot = true, image_uuid = %q, compression = "lz4" },
    { size = 20480 },
  ]
  nics = [{ interface = "net0", nic_tag = "admin", ips = ["dhcp"] }]
}
`, hvmImage),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("disks").AtSliceIndex(0).AtMapKey("size"), knownvalue.Int64Exact(10240)),
				statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("disks").AtSliceIndex(1).AtMapKey("boot"), knownvalue.Bool(false)),
				statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("disks").AtSliceIndex(1).AtMapKey("image_uuid"), knownvalue.Null()),
				statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("image_uuid"), knownvalue.Null()),
				statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("primary_ip"), knownvalue.StringExact("")),
				statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("nics").AtSliceIndex(0).AtMapKey("model"), knownvalue.StringExact("virtio")),
			},
			Check: func(*terraform.State) error {
				if _, ok := fake.Nodes["gz1"].Installed[hvmImage]; !ok {
					return fmt.Errorf("disk image not imported")
				}
				return nil
			},
		}},
	})
}

func lxConfig(kernel string) string {
	kv := ""
	if kernel != "" {
		kv = fmt.Sprintf("kernel_version = %q", kernel)
	}
	return providerBlock + fmt.Sprintf(`
resource "smartos_machine" "lx" {
  node_name  = "gz1"
  alias      = "debian"
  brand      = "lx"
  image_uuid = %q
  %s
  nics = [{ interface = "net0", nic_tag = "admin", ips = ["10.0.0.60/24"] }]
}
`, lxImage, kv)
}

// lx zones need kernel_version, which the provider takes from the image when
// it is not set, and vmadm renames their net0 to eth0: neither may cause a
// diff, after create or after import.
func TestMachineLX(t *testing.T) {
	for _, kernel := range []string{"", "4.4"} {
		t.Run("kernel="+kernel, func(t *testing.T) {
			fake := newFake()
			want := kernel
			if want == "" {
				want = "5.10.0"
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(fake),
				Steps: []resource.TestStep{
					{
						Config: lxConfig(kernel),
						ConfigStateChecks: []statecheck.StateCheck{
							statecheck.ExpectKnownValue("smartos_machine.lx", tfjsonpath.New("kernel_version"), knownvalue.StringExact(want)),
							statecheck.ExpectKnownValue("smartos_machine.lx", tfjsonpath.New("nics").AtSliceIndex(0).AtMapKey("interface"), knownvalue.StringExact("net0")),
						},
						Check: func(s *terraform.State) error {
							id := s.RootModule().Resources["smartos_machine.lx"].Primary.Attributes["uuid"]
							nic := fake.VM("gz1", id)["nics"].([]any)[0].(map[string]any)
							if nic["interface"] != "eth0" {
								return fmt.Errorf("fake did not rename the NIC: %v", nic)
							}
							return nil
						},
					},
					{ResourceName: "smartos_machine.lx", ImportState: true, ImportStateVerify: true},
				},
			})
		})
	}
}

func bhyveConfig(ram, vcpus, flex int, extra string) string {
	return providerBlock + fmt.Sprintf(`
resource "smartos_machine" "vm" {
  node_name = "gz1"
  alias     = "bhyve"
  brand     = "bhyve"
  ram       = %d
  vcpus     = %d
  disks     = [{ boot = true, image_uuid = %q }]
  nics      = [{ interface = "net0", nic_tag = "admin", ips = ["dhcp"] }]
  %s
  %s
}
`, ram, vcpus, hvmImage, map[bool]string{true: fmt.Sprintf("flexible_disk_size = %d", flex)}[flex > 0], extra)
}

const bhyveExtras = `
  bootrom          = "uefi"
  bhyve_extra_opts = "-w"
  vnc_port         = 5901
  vnc_password     = "secret12"
`

// TestMachineBhyveUpdates: ram and vcpus change in place with a reboot of
// a running VM; flexible_disk_size changes live; removing the bhyve options
// clears them; import reads them back.
func TestMachineBhyveUpdates(t *testing.T) {
	fake := newFake()
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	var id string
	vm := func() map[string]any { return fake.VM("gz1", id) }
	update := plancheck.ExpectResourceAction("smartos_machine.vm", plancheck.ResourceActionUpdate)
	expect := func(want int, check func(map[string]any) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			if got := fake.Reboots[id]; got != want {
				return fmt.Errorf("%d reboots, want %d", got, want)
			}
			if check != nil {
				return check(vm())
			}
			return nil
		}
	}

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			{
				Config: bhyveConfig(1024, 1, 20480, bhyveExtras),
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.vm", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("max_physical_memory"), knownvalue.Int64Exact(2304)),
				},
				Check: func(s *terraform.State) error {
					id = s.RootModule().Resources["smartos_machine.vm"].Primary.Attributes["uuid"]
					v := vm()
					if v["bootrom"] != "uefi" || v["bhyve_extra_opts"] != "-w" || v["vnc_port"] != 5901.0 || v["vnc_password"] != "secret12" || v["flexible_disk_size"] != 20480.0 {
						return fmt.Errorf("created with %v", v)
					}
					return nil
				},
			},
			{
				Config:           bhyveConfig(2048, 2, 20480, bhyveExtras),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.vm", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("max_physical_memory"), knownvalue.Int64Exact(3328)),
				},
				Check: expect(1, func(v map[string]any) error {
					if v["ram"] != 2048.0 || v["vcpus"] != 2.0 {
						return fmt.Errorf("not resized: %v", v)
					}
					return nil
				}),
			},
			{
				Config:           bhyveConfig(2048, 2, 40960, bhyveExtras),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				Check:            expect(1, nil), // live: no reboot
			},
			{
				Config:           bhyveConfig(2048, 2, 0, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				Check: expect(2, func(v map[string]any) error {
					if v["bootrom"] != "bios" {
						return fmt.Errorf("bootrom %v, want bios", v["bootrom"])
					}
					for _, k := range []string{"bhyve_extra_opts", "vnc_port", "vnc_password", "flexible_disk_size"} {
						if _, ok := v[k]; ok {
							return fmt.Errorf("%s not cleared: %v", k, v[k])
						}
					}
					return nil
				}),
			},
			{
				PreConfig:        func() { fake.SetVM("gz1", id, map[string]any{"state": "stopped"}) },
				Config:           bhyveConfig(2048, 4, 0, bhyveExtras),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				Check:            expect(2, nil), // stopped: no reboot
			},
			// An imported bootrom is left unmanaged until configured.
			{ResourceName: "smartos_machine.vm", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"bootrom"}},
		},
	})
}

// A NoCloud image: vmadm picks its uefi bootrom and adds a CIDATA disk,
// neither of which may show up as drift.
func TestMachineNoCloud(t *testing.T) {
	const noCloudImage = "95766d4b-a225-4755-b630-1eae6b34b447"
	fake := newFake()
	fake.AddAvailableImage("gz1", smartostest.Image{
		UUID: noCloudImage, Name: "alpine-3.23-nocloud", Version: "20260501",
		DiskDriver: "virtio", NICDriver: "virtio", Bootrom: "uefi", NoCloud: true,
	})
	config := providerBlock + fmt.Sprintf(`
resource "smartos_machine" "vm" {
  node_name = "gz1"
  alias     = "nocloud"
  brand     = "bhyve"
  ram       = 1024
  disks     = [{ boot = true, image_uuid = %q }]

  flexible_disk_size = 20480
  nics      = [{ interface = "net0", nic_tag = "admin", ips = ["dhcp"] }]
  customer_metadata = {
    "cloud-init:user-data" = "#cloud-config\n{}\n"
  }
}
`, noCloudImage)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("disks"), knownvalue.ListSizeExact(1)),
					statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("disks").AtSliceIndex(0).AtMapKey("model"), knownvalue.StringExact("virtio")),
					statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("bootrom"), knownvalue.Null()),
				},
				Check: func(s *terraform.State) error {
					vm := fake.VM("gz1", s.RootModule().Resources["smartos_machine.vm"].Primary.Attributes["uuid"])
					if vm["bootrom"] != "uefi" || len(asList(vm["disks"])) != 2 {
						return fmt.Errorf("vmadm should have set uefi and added a CIDATA disk: bootrom %v, disks %v", vm["bootrom"], vm["disks"])
					}
					if vm["flexible_disk_size"] != 20496.0 {
						return fmt.Errorf("vmadm should have added the CIDATA disk to flexible_disk_size: %v", vm["flexible_disk_size"])
					}
					return nil
				},
			},
			{Config: config, ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}}},
			// An import records what vmadm reports, CIDATA disk included.
			{ResourceName: "smartos_machine.vm", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"flexible_disk_size"}},
		},
	})
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

// failingCreate lets vmadm create the VM, then reports failure, as when
// provisioning times out.
type failingCreate struct {
	*smartostest.Runner
	fail bool
}

func (f *failingCreate) Run(ctx context.Context, node, cmd string, stdin []byte) ([]byte, []byte, error) {
	out, errOut, err := f.Runner.Run(ctx, node, cmd, stdin)
	if err == nil && f.fail && strings.HasPrefix(cmd, "vmadm create") {
		f.fail = false
		return out, errOut, &smartos.ExitError{Command: cmd, Status: 1, Stderr: "provisioning timed out"}
	}
	return out, errOut, err
}

func TestMachineFailedCreateIsTainted(t *testing.T) {
	fake := &failingCreate{Runner: newFake(), fail: true}
	cfg := zoneConfig("web", "", "10.0.0.5/24", 20)
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			{Config: cfg, ExpectError: regexp.MustCompile("provisioning timed out")},
			{
				Config: cfg,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.web", plancheck.ResourceActionDestroyBeforeCreate)},
				},
			},
		},
		CheckDestroy: func(*terraform.State) error {
			if n := len(fake.Nodes["gz1"].VMs); n != 0 {
				return fmt.Errorf("%d VMs left after destroy", n)
			}
			return nil
		},
	})
}

func TestImageNotFound(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(newFake()),
		Steps: []resource.TestStep{{
			Config: providerBlock + `
data "smartos_image" "x" {
  node_name = "gz1"
  name      = "nope"
  version   = "1"
}
`,
			ExpectError: regexp.MustCompile("Image not found"),
		}},
	})
}

func TestImageMostRecent(t *testing.T) {
	f := newFake()
	const older, newer, lx = "00000000-0000-4000-8000-00000000000a", "00000000-0000-4000-8000-00000000000b", "00000000-0000-4000-8000-00000000000c"
	f.AddAvailableImage("gz1", smartostest.Image{UUID: older, Name: "ubuntu-26.04", Version: "20260101", Type: "zvol", PublishedAt: "2026-01-01T00:00:00Z"})
	f.AddAvailableImage("gz1", smartostest.Image{UUID: newer, Name: "ubuntu-26.04", Version: "20260601", Type: "zvol", PublishedAt: "2026-06-01T00:00:00Z"})
	f.AddAvailableImage("gz1", smartostest.Image{UUID: lx, Name: "ubuntu-26.04", Version: "20261001", Type: "lx-dataset", PublishedAt: "2026-10-01T00:00:00Z"})
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(f),
		Steps: []resource.TestStep{{
			Config: providerBlock + `
data "smartos_image" "vm" {
  node_name   = "gz1"
  name        = "ubuntu-26.04"
  type        = "zvol"
  most_recent = true
}
data "smartos_image" "exact" {
  node_name = "gz1"
  name      = "ubuntu-26.04"
  version   = "20260101"
}
`,
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.smartos_image.vm", tfjsonpath.New("id"), knownvalue.StringExact(newer)),
				statecheck.ExpectKnownValue("data.smartos_image.vm", tfjsonpath.New("version"), knownvalue.StringExact("20260601")),
				statecheck.ExpectKnownValue("data.smartos_image.vm", tfjsonpath.New("published_at"), knownvalue.StringExact("2026-06-01T00:00:00Z")),
				statecheck.ExpectKnownValue("data.smartos_image.exact", tfjsonpath.New("id"), knownvalue.StringExact(older)),
				statecheck.ExpectKnownValue("data.smartos_image.exact", tfjsonpath.New("type"), knownvalue.StringExact("zvol")),
			},
		}, {
			Config: providerBlock + `
data "smartos_image" "x" {
  node_name   = "gz1"
  name        = "ubuntu-26.04"
  most_recent = true
}
`,
			ExpectError: regexp.MustCompile(`several types \(lx-dataset, zvol\): set type`),
		}},
	})
}

func TestImageSelectionInvalid(t *testing.T) {
	for name, tc := range map[string]struct{ attrs, err string }{
		"both":     {`version = "1"` + "\n" + `most_recent = true`, "Set either version or most_recent"},
		"neither":  {``, "Set version, or most_recent = true"},
		"false":    {`most_recent = false`, "Set version, or most_recent = true"},
		"bad type": {`version = "1"` + "\n" + `type = "bhyve"`, "value must be one of"},
	} {
		t.Run(name, func(t *testing.T) {
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(newFake()),
				Steps: []resource.TestStep{{
					Config: providerBlock + `
data "smartos_image" "x" {
  node_name = "gz1"
  name      = "base-64-lts"
  ` + tc.attrs + `
}
`,
					ExpectError: regexp.MustCompile(tc.err),
				}},
			})
		})
	}
}

func TestProviderRequiresKnownHosts(t *testing.T) {
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: map[string]func() (tfprotov6.ProviderServer, error){
			"smartos": providerserver.NewProtocol6WithError(New("test")()),
		},
		Steps: []resource.TestStep{{
			Config: `
provider "smartos" {
  hosts            = { gz1 = "192.0.2.10" }
  password         = "x"
  known_hosts_file = "/nonexistent/known_hosts"
}
data "smartos_image" "x" {
  node_name = "gz1"
  name      = "base-64-lts"
  version   = "24.4.1"
}
`,
			ExpectError: regexp.MustCompile("known_hosts file"),
		}},
	})
}

func TestParseMachineID(t *testing.T) {
	if n, id, err := parseMachineID("gz1/" + zoneImage); err != nil || n != "gz1" || id != zoneImage {
		t.Errorf("valid ID: %q %q %v", n, id, err)
	}
	for _, bad := range []string{"", "gz1", "/" + zoneImage, "gz1/not-a-uuid", zoneImage} {
		if _, _, err := parseMachineID(bad); err == nil {
			t.Errorf("parseMachineID(%q) succeeded", bad)
		}
	}
}
