package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

// nicsConfig is a VM of the given brand with the given nics list.
func nicsConfig(brand, nics string) string {
	extra := map[string]string{
		"joyent": fmt.Sprintf("image_uuid = %q\n  quota = 10", zoneImage),
		"lx":     fmt.Sprintf("image_uuid = %q\n  quota = 10", lxImage),
		"bhyve":  fmt.Sprintf("ram = 1024\n  vcpus = 1\n  disks = [{ boot = true, image_uuid = %q }]", hvmImage),
	}[brand]
	return providerBlock + fmt.Sprintf(`
resource "smartos_machine" "vm" {
  node_name = "gz1"
  alias     = "nics"
  brand     = %q
  %s
  nics = %s
}
`, brand, extra, nics)
}

const (
	nicA  = `{ interface = "net0", nic_tag = "admin", ips = ["10.0.0.5/24"], gateways = ["10.0.0.1"] }`
	nicA2 = `{ interface = "net0", nic_tag = "admin", vlan_id = 15, ips = ["10.0.0.6/24"], gateways = ["10.0.0.1"] }`
	nicB  = `{ interface = "net1", nic_tag = "admin", ips = ["10.1.0.5/24"] }`
	nicBP = `{ interface = "net1", nic_tag = "admin", ips = ["10.1.0.5/24"], primary = true }`
)

// TestMachineNICChanges adds, changes, moves the primary flag between and
// removes NICs in place on each brand, rebooting the VM each time, and
// checks that no diff is left behind.
func TestMachineNICChanges(t *testing.T) {
	for _, brand := range []string{"joyent", "lx", "bhyve"} {
		t.Run(brand, func(t *testing.T) {
			fake := newFake()
			sameUUID := statecheck.CompareValue(compare.ValuesSame())
			var id string
			update := plancheck.ExpectResourceAction("smartos_machine.vm", plancheck.ResourceActionUpdate)
			nics := func(want int, primaryIfc string, reboots int) resource.TestCheckFunc {
				return func(s *terraform.State) error {
					id = s.RootModule().Resources["smartos_machine.vm"].Primary.Attributes["uuid"]
					vm := fake.VM("gz1", id)
					list, _ := vm["nics"].([]any)
					if len(list) != want {
						return fmt.Errorf("%d NICs, want %d: %v", len(list), want, list)
					}
					for _, n := range list {
						nic := n.(map[string]any)
						ifc := strings.Replace(nic["interface"].(string), "eth", "net", 1)
						if (nic["primary"] == true) != (ifc == primaryIfc) {
							return fmt.Errorf("primary flag wrong: %v", list)
						}
						if brand == "bhyve" && nic["model"] == nil {
							return fmt.Errorf("HVM NIC without model: %v", nic)
						}
					}
					if got := fake.Reboots[id]; got != reboots {
						return fmt.Errorf("%d reboots, want %d", got, reboots)
					}
					return nil
				}
			}
			step := func(config string, check resource.TestCheckFunc, plan ...plancheck.PlanCheck) resource.TestStep {
				return resource.TestStep{
					Config:            nicsConfig(brand, config),
					ConfigPlanChecks:  resource.ConfigPlanChecks{PreApply: plan},
					ConfigStateChecks: []statecheck.StateCheck{sameUUID.AddStateValue("smartos_machine.vm", tfjsonpath.New("uuid"))},
					Check:             check,
				}
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: factories(fake),
				Steps: []resource.TestStep{
					step("["+nicA+"]", nics(1, "net0", 0)),
					step("["+nicA+", "+nicB+"]", nics(2, "net0", 1), update),
					step("["+nicA2+", "+nicB+"]", nics(2, "net0", 2), update),
					step("["+nicA2+", "+nicBP+"]", resource.ComposeTestCheckFunc(
						nics(2, "net1", 3),
						resource.TestCheckResourceAttr("smartos_machine.vm", "nics.0.primary", "false"),
						resource.TestCheckResourceAttr("smartos_machine.vm", "primary_ip", "10.1.0.5"),
					), update),
					step("["+nicA2+"]", resource.ComposeTestCheckFunc(
						nics(1, "net0", 4),
						resource.TestCheckResourceAttr("smartos_machine.vm", "primary_ip", "10.0.0.6"),
						resource.TestCheckResourceAttr("smartos_machine.vm", "nics.0.vlan_id", "15"),
					), update),
					{
						ResourceName:            "smartos_machine.vm",
						ImportState:             true,
						ImportStateVerify:       true,
						ImportStateIdFunc:       func(*terraform.State) (string, error) { return "gz1/" + id, nil },
						ImportStateVerifyIgnore: []string{"bootrom"},
					},
				},
			})
		})
	}
}

func disksConfig(fds string, disks ...string) string {
	if fds != "" {
		fds = "flexible_disk_size = " + fds
	}
	return providerBlock + fmt.Sprintf(`
resource "smartos_machine" "vm" {
  node_name = "gz1"
  alias     = "disks"
  brand     = "bhyve"
  ram       = 1024
  vcpus     = 1
  %s
  disks = [
    { boot = true, image_uuid = %q },
    %s
  ]
  nics = [{ interface = "net0", nic_tag = "admin", ips = ["dhcp"] }]
}
`, fds, hvmImage, strings.Join(disks, ",\n    "))
}

// TestMachineDiskChanges adds, grows, changes and removes disks in place,
// stopping and starting the VM around each change, and checks the plan-time
// rules: growing needs flexible_disk_size, and shrinking replaces the VM.
func TestMachineDiskChanges(t *testing.T) {
	fake := newFake()
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	var id string
	update := plancheck.ExpectResourceAction("smartos_machine.vm", plancheck.ResourceActionUpdate)
	disks := func(sizes []float64, stops int, check func([]any) error) resource.TestCheckFunc {
		return func(s *terraform.State) error {
			id = s.RootModule().Resources["smartos_machine.vm"].Primary.Attributes["uuid"]
			vm := fake.VM("gz1", id)
			list, _ := vm["disks"].([]any)
			var got []float64
			for _, d := range list {
				got = append(got, d.(map[string]any)["size"].(float64))
			}
			if fmt.Sprint(got) != fmt.Sprint(sizes) {
				return fmt.Errorf("disk sizes %v, want %v", got, sizes)
			}
			if n := fake.Stops[id]; n != stops {
				return fmt.Errorf("%d stops, want %d", n, stops)
			}
			if vm["state"] != "running" {
				return fmt.Errorf("VM %s after the change", vm["state"])
			}
			if check != nil {
				return check(list)
			}
			return nil
		}
	}
	step := func(config string, check resource.TestCheckFunc, plan ...plancheck.PlanCheck) resource.TestStep {
		return resource.TestStep{
			Config:            config,
			ConfigPlanChecks:  resource.ConfigPlanChecks{PreApply: plan},
			ConfigStateChecks: []statecheck.StateCheck{sameUUID.AddStateValue("smartos_machine.vm", tfjsonpath.New("uuid"))},
			Check:             check,
		}
	}
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			step(disksConfig("", "{ size = 1024 }"), disks([]float64{10240, 1024}, 0, nil)),
			// Without flexible_disk_size there is no room to add or grow.
			{
				Config:      disksConfig("", "{ size = 1024 }", "{ size = 512 }"),
				ExpectError: regexp.MustCompile(`Disks need flexible_disk_size to grow`),
			},
			{
				Config:      disksConfig("12000", "{ size = 1024 }", "{ size = 2048 }"),
				ExpectError: regexp.MustCompile(`Disks do not fit in flexible_disk_size`),
			},
			// Raising flexible_disk_size alone needs no restart.
			step(disksConfig("20480", "{ size = 1024 }"), disks([]float64{10240, 1024}, 0, nil), update),
			step(disksConfig("20480", "{ size = 1024 }", "{ size = 512 }"), disks([]float64{10240, 1024, 512}, 1, nil), update),
			step(disksConfig("20480", "{ size = 2048, model = \"ahci\" }", "{ size = 512 }"), disks([]float64{10240, 2048, 512}, 2, func(l []any) error {
				if m := l[1].(map[string]any)["model"]; m != "ahci" {
					return fmt.Errorf("disk 1 model %v", m)
				}
				return nil
			}), update),
			// Removing the last disk destroys it.
			step(disksConfig("20480", "{ size = 2048, model = \"ahci\" }"), disks([]float64{10240, 2048}, 3, nil), update),
			// Shrinking replaces the VM.
			{
				Config: disksConfig("20480", "{ size = 1024 }"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction("smartos_machine.vm", plancheck.ResourceActionDestroyBeforeCreate),
				}},
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("smartos_machine.vm", tfjsonpath.New("disks").AtSliceIndex(1).AtMapKey("size"), knownvalue.Int64Exact(1024)),
				},
			},
		},
	})
}
