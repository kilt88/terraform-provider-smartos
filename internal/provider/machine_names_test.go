package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	fwresource "github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos/smartostest"
)

// hostname and dns_domain reach vmadm, change in place, and keep their value
// when removed from the configuration.
func TestMachineNames(t *testing.T) {
	const rsc = "smartos_machine.lx"
	fake := newFake()
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	var id string
	config := func(attrs string) string {
		return strings.Replace(lxConfig(""), "  nics", "  "+attrs+"\n  nics", 1)
	}
	step := func(attrs string, hostname, domain any, action plancheck.ResourceActionType) resource.TestStep {
		return resource.TestStep{
			Config: config(attrs),
			ConfigPlanChecks: resource.ConfigPlanChecks{
				PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(rsc, action)},
			},
			ConfigStateChecks: []statecheck.StateCheck{sameUUID.AddStateValue(rsc, tfjsonpath.New("uuid"))},
			Check: func(s *terraform.State) error {
				a := s.RootModule().Resources[rsc].Primary.Attributes
				id = a["uuid"]
				vm := fake.VM("gz1", id)
				if vm["hostname"] != hostname || vm["dns_domain"] != domain {
					return fmt.Errorf("vmadm has hostname %v and dns_domain %v, want %v and %v", vm["hostname"], vm["dns_domain"], hostname, domain)
				}
				if h, _ := hostname.(string); a["hostname"] != h || a["dns_domain"] != domain {
					return fmt.Errorf("state has hostname %q and dns_domain %q, want %v and %v", a["hostname"], a["dns_domain"], hostname, domain)
				}
				if n := fake.Reboots[id]; n != 0 {
					return fmt.Errorf("rebooted %d times", n)
				}
				return nil
			},
		}
	}
	named := `hostname = "web1"
  dns_domain = "example.com"`
	drift := step(named, "web1", "example.com", plancheck.ResourceActionUpdate)
	drift.PreConfig = func() { fake.SetVM("gz1", id, map[string]any{"hostname": "other", "dns_domain": "other.example"}) }

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			step("", nil, "local", plancheck.ResourceActionCreate),
			step(named, "web1", "example.com", plancheck.ResourceActionUpdate),
			{ResourceName: rsc, ImportState: true, ImportStateVerify: true},
			drift,
			step("", "web1", "example.com", plancheck.ResourceActionNoop),
		},
	})

	// Set at creation.
	fake, id = newFake(), ""
	sameUUID = statecheck.CompareValue(compare.ValuesSame())
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps:                    []resource.TestStep{step(named, "web1", "example.com", plancheck.ResourceActionCreate)},
	})
}

func TestMachineNamesInvalid(t *testing.T) {
	step := func(config, want string) resource.TestStep {
		return resource.TestStep{Config: config, PlanOnly: true, ExpectError: regexp.MustCompile(want)}
	}
	lx := func(attr string) string { return strings.Replace(lxConfig(""), "  nics", "  "+attr+"\n  nics", 1) }
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(newFake()),
		Steps: []resource.TestStep{
			step(lx(`hostname = "web_1"`), "letters, digits and hyphens"),
			step(lx(`hostname = "a;reboot"`), "letters, digits and hyphens"),
			step(lx(`hostname = ""`), "letters, digits and hyphens"),
			step(lx(`hostname = "`+strings.Repeat("a", 64)+`"`), "at most 63"),
			step(lx(`dns_domain = "example.com."`), "letters, digits and hyphens"),
		},
	})
}

// The dns_domain of an HVM is set with zonecfg, before the VM first starts.
func TestMachineHVMDomain(t *testing.T) {
	const rsc = "smartos_machine.vm"
	fake := newFake()
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	step := func(extra string, domain any, state string, autoboot bool, action plancheck.ResourceActionType) resource.TestStep {
		return resource.TestStep{
			Config:           bhyveConfig(1024, 1, 0, extra),
			ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(rsc, action)}},
			Check: func(s *terraform.State) error {
				a := s.RootModule().Resources[rsc].Primary.Attributes
				vm := fake.VM("gz1", a["uuid"])
				if d, _ := domain.(string); vm["dns_domain"] != domain || a["dns_domain"] != d {
					return fmt.Errorf("dns_domain is %v in vmadm and %q in state, want %v", vm["dns_domain"], a["dns_domain"], domain)
				}
				if vm["state"] != state || vm["autoboot"] != autoboot || a["autoboot"] != fmt.Sprint(autoboot) {
					return fmt.Errorf("VM is %v with autoboot %v (%s in state), want %s and %v", vm["state"], vm["autoboot"], a["autoboot"], state, autoboot)
				}
				return nil
			},
		}
	}
	steps := []resource.TestStep{
		step("", nil, "running", true, plancheck.ResourceActionCreate),
		step(`dns_domain = "a.example"`, "a.example", "running", true, plancheck.ResourceActionUpdate), // added
		step(`dns_domain = "b.example"`, "b.example", "running", true, plancheck.ResourceActionUpdate), // changed
	}
	for i := range steps {
		steps[i].ConfigStateChecks = []statecheck.StateCheck{sameUUID.AddStateValue(rsc, tfjsonpath.New("uuid"))}
	}
	steps = append(steps, resource.TestStep{ResourceName: rsc, ImportState: true, ImportStateVerify: true})
	resource.UnitTest(t, resource.TestCase{ProtoV6ProviderFactories: factories(fake), Steps: steps})

	for _, tc := range []struct {
		extra, state string
		autoboot     bool
	}{
		{`dns_domain = "a.example"`, "running", true},
		{"dns_domain = \"a.example\"\n  autoboot = false", "stopped", false},
	} {
		fake = newFake()
		resource.UnitTest(t, resource.TestCase{
			ProtoV6ProviderFactories: factories(fake),
			Steps:                    []resource.TestStep{step(tc.extra, "a.example", tc.state, tc.autoboot, plancheck.ResourceActionCreate)},
		})
		var order []string
		for _, c := range fake.Commands {
			f := strings.Fields(strings.TrimPrefix(c, "gz1: "))
			if f[0] == "zonecfg" || f[0] == "vmadm" && (f[1] == "create" || f[1] == "start") {
				order = append(order, strings.Join(f[:2], " "))
			}
		}
		want := "vmadm create, zonecfg -z"
		if tc.autoboot {
			want += ", vmadm start"
		}
		if got := strings.Join(order, ", "); got != want {
			t.Errorf("ran %s, want %s", got, want)
		}
	}
}

func TestMachineHVMDomainNoCloud(t *testing.T) {
	const image = "95766d4b-a225-4755-b630-1eae6b34b447"
	fake := newFake()
	fake.AddAvailableImage("gz1", smartostest.Image{UUID: image, Name: "alpine-3.23-nocloud", Version: "20260501", NoCloud: true})
	config := func(domain string) string {
		return strings.Replace(bhyveConfig(1024, 1, 0, domain), hvmImage, image, 1)
	}
	wantErr := regexp.MustCompile("NoCloud")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: factories(fake),
		Steps: []resource.TestStep{
			{Config: config(`dns_domain = "a.example"`), ExpectError: wantErr},
			{
				PreConfig: func() {
					if n := len(fake.Nodes["gz1"].VMs); n != 0 {
						t.Errorf("%d VMs left behind", n)
					}
				},
				Config: config(""),
			},
			{Config: config(`dns_domain = "a.example"`), ExpectError: wantErr},
		},
	})
}

func TestWarnNames(t *testing.T) {
	model := func(brand, hostname, domain, image string) machineModel {
		return machineModel{
			Brand: types.StringValue(brand), Hostname: nonEmpty(hostname), DNSDomain: nonEmpty(domain), ImageUUID: types.StringValue(image),
		}
	}
	for _, tc := range []struct {
		name        string
		plan, state machineModel
		want        int
	}{
		{"no change", model("lx", "a", "x", "i"), model("lx", "a", "x", "i"), 0},
		{"both", model("lx", "b", "y", "i"), model("lx", "a", "x", "i"), 2},
		{"hostname set on an existing VM", model("bhyve", "b", "", "i"), model("bhyve", "", "", "i"), 1},
		{"replaced", model("lx", "b", "y", "j"), model("lx", "a", "x", "i"), 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var resp fwresource.ModifyPlanResponse
			warnNames(tc.plan, tc.state, &resp)
			if n := resp.Diagnostics.WarningsCount(); n != tc.want || resp.Diagnostics.HasError() {
				t.Errorf("got %d warnings, want %d: %v", n, tc.want, resp.Diagnostics)
			}
		})
	}
}
