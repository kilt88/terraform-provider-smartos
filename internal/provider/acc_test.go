package provider

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/compare"
	"github.com/hashicorp/terraform-plugin-testing/helper/acctest"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

// Acceptance tests run against a real SmartOS node and create real VMs.
// They run only with TF_ACC=1 and SMARTOS_ACC_HOST set; see `make testacc`.
//
//	SMARTOS_ACC_HOST              node address, "host" or "host:port" (required)
//	SMARTOS_ACC_PRIVATE_KEY_FILE  SSH key (otherwise ssh-agent / SMARTOS_PASSWORD)
//	SMARTOS_ACC_KNOWN_HOSTS_FILE  known_hosts with the node's key (default ~/.ssh/known_hosts)
//	SMARTOS_ACC_NETWORK           subnet for test NICs (default 10.0.2.0/24)
//	SMARTOS_ACC_GATEWAY           its gateway (default 10.0.2.2)
//	SMARTOS_ACC_FIRST_IP          first address tests may use (default .200 of the subnet)
//	SMARTOS_ACC_LAST_IP           last address tests may use (default: end of the subnet)
//	SMARTOS_ACC_NIC_TAG           NIC tag of that network (default admin)
//	SMARTOS_ACC_VLAN_ID           VLAN ID of that network (default none)
//	SMARTOS_ACC_SKIP_HVM          set to skip bhyve (no nested virtualization)
//
// Images default to ones on images.smartos.org; override with
// SMARTOS_ACC_ZONE_IMAGE, SMARTOS_ACC_LX_IMAGE, SMARTOS_ACC_HVM_IMAGE and
// SMARTOS_ACC_NOCLOUD_IMAGE.
const accNode = "acc"

func accEnv(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func accPreCheck(t *testing.T) {
	t.Helper()
	if os.Getenv("SMARTOS_ACC_HOST") == "" {
		t.Skip("SMARTOS_ACC_HOST is not set")
	}
}

func accFactories() map[string]func() (tfprotov6.ProviderServer, error) {
	return map[string]func() (tfprotov6.ProviderServer, error){
		"smartos": providerserver.NewProtocol6WithError(New("acc")()),
	}
}

func accProviderBlock() string {
	var b strings.Builder
	fmt.Fprintf(&b, "provider \"smartos\" {\n  hosts = { %s = %q }\n", accNode, os.Getenv("SMARTOS_ACC_HOST"))
	if f := os.Getenv("SMARTOS_ACC_PRIVATE_KEY_FILE"); f != "" {
		fmt.Fprintf(&b, "  private_key = file(%q)\n", f)
	}
	if f := os.Getenv("SMARTOS_ACC_KNOWN_HOSTS_FILE"); f != "" {
		fmt.Fprintf(&b, "  known_hosts_file = %q\n", f)
	}
	b.WriteString("}\n")
	return b.String()
}

// accClient talks to the node directly, to make changes behind Terraform's
// back and to check what was destroyed.
func accClient(t *testing.T) *smartos.Client {
	t.Helper()
	cfg := smartos.SSHConfig{
		Hosts:          map[string]string{accNode: os.Getenv("SMARTOS_ACC_HOST")},
		User:           accEnv("SMARTOS_USER", "root"),
		Password:       os.Getenv("SMARTOS_PASSWORD"),
		AgentSocket:    os.Getenv("SSH_AUTH_SOCK"),
		KnownHostsFile: os.Getenv("SMARTOS_ACC_KNOWN_HOSTS_FILE"),
	}
	if cfg.KnownHostsFile == "" {
		home, _ := os.UserHomeDir()
		cfg.KnownHostsFile = home + "/.ssh/known_hosts"
	}
	if f := os.Getenv("SMARTOS_ACC_PRIVATE_KEY_FILE"); f != "" {
		key, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		cfg.PrivateKey = string(key)
	}
	r, err := smartos.NewSSHRunner(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return &smartos.Client{Runner: r}
}

var accNextIP atomic.Int32

// accIP hands out a distinct address on the test network, with prefix length.
func accIP(t *testing.T) string {
	t.Helper()
	prefix, err := netip.ParsePrefix(accEnv("SMARTOS_ACC_NETWORK", "10.0.2.0/24"))
	if err != nil {
		t.Fatal(err)
	}
	first := prefix.Addr().As4()
	first[3] = 200
	start := netip.AddrFrom4(first)
	if s := os.Getenv("SMARTOS_ACC_FIRST_IP"); s != "" {
		if start, err = netip.ParseAddr(s); err != nil {
			t.Fatal(err)
		}
	}
	ip := start
	for range accNextIP.Add(1) - 1 {
		ip = ip.Next()
	}
	if !prefix.Contains(ip) {
		t.Fatalf("ran out of test addresses in %s", prefix)
	}
	if s := os.Getenv("SMARTOS_ACC_LAST_IP"); s != "" {
		last, err := netip.ParseAddr(s)
		if err != nil {
			t.Fatal(err)
		}
		if ip.Compare(last) > 0 {
			t.Fatalf("ran out of test addresses: %s is past SMARTOS_ACC_LAST_IP %s", ip, last)
		}
	}
	return fmt.Sprintf("%s/%d", ip, prefix.Bits())
}

// accNIC is net0 on the test network. SMARTOS_ACC_VLAN_ID puts it on a VLAN.
func accNIC(ip string) string {
	vlan := ""
	if v := os.Getenv("SMARTOS_ACC_VLAN_ID"); v != "" {
		vlan = "\n    vlan_id   = " + v
	}
	return fmt.Sprintf(`{
    interface = "net0"
    nic_tag   = %q%s
    ips       = [%q]
    gateways  = [%q]
  }`, accEnv("SMARTOS_ACC_NIC_TAG", "admin"), vlan, ip, accEnv("SMARTOS_ACC_GATEWAY", "10.0.2.2"))
}

func accVMID(s *terraform.State, name string) (string, error) {
	rs, ok := s.RootModule().Resources[name]
	if !ok {
		return "", fmt.Errorf("%s not in state", name)
	}
	return rs.Primary.Attributes["uuid"], nil
}

func accCheckDestroyed(t *testing.T, c *smartos.Client) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		for name, rs := range s.RootModule().Resources {
			if rs.Type != "smartos_machine" {
				continue
			}
			exists, err := c.MachineExists(context.Background(), accNode, rs.Primary.Attributes["uuid"])
			if err != nil {
				return err
			}
			if exists {
				return fmt.Errorf("%s (%s) still exists", name, rs.Primary.Attributes["uuid"])
			}
		}
		return nil
	}
}

func TestAccImageDataSource(t *testing.T) {
	accPreCheck(t)
	t.Parallel()
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: accFactories(),
		Steps: []resource.TestStep{{
			Config: accProviderBlock() + fmt.Sprintf(`
data "smartos_image" "base" {
  node_name = %q
  name      = "base-64-lts"
  version   = "25.4.0"
}
`, accNode),
			ConfigStateChecks: []statecheck.StateCheck{
				statecheck.ExpectKnownValue("data.smartos_image.base", tfjsonpath.New("id"),
					knownvalue.StringRegexp(regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`))),
			},
		}},
	})
}

func accZoneConfig(alias, ip string, quota int, metadata string) string {
	return accProviderBlock() + fmt.Sprintf(`
resource "smartos_machine" "zone" {
  node_name           = %[1]q
  alias               = %[2]q
  brand               = "joyent"
  image_uuid          = %[3]q
  max_physical_memory = 256
  quota               = %[4]d
  cpu_cap             = 100
  hostname            = "%[2]s-host"
  dns_domain          = "acc.example"
  customer_metadata   = { %[5]s }
  nics                = [%[6]s]
}
`, accNode, alias, accEnv("SMARTOS_ACC_ZONE_IMAGE", "b933df4b-b8f4-4bef-ad1e-236a20304496"), quota, metadata, accNIC(ip))
}

// TestAccMachineZone covers a joyent zone: create, in-place update, import,
// drift made outside Terraform, and re-creation after an outside delete.
func TestAccMachineZone(t *testing.T) {
	accPreCheck(t)
	t.Parallel()
	c := accClient(t)
	alias := "tf-acc-" + acctest.RandString(6)
	ip := accIP(t)
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	var id string
	capture := func(s *terraform.State) (err error) {
		id, err = accVMID(s, "smartos_machine.zone")
		return err
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: accFactories(),
		CheckDestroy:             accCheckDestroyed(t, c),
		Steps: []resource.TestStep{
			{
				Config: accZoneConfig(alias, ip, 5, `role = "acc"`),
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.zone", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.zone", tfjsonpath.New("primary_ip"), knownvalue.StringExact(strings.Split(ip, "/")[0])),
					statecheck.ExpectKnownValue("smartos_machine.zone", tfjsonpath.New("autoboot"), knownvalue.Bool(true)),
					statecheck.ExpectKnownValue("smartos_machine.zone", tfjsonpath.New("ram"), knownvalue.Null()),
				},
				Check: capture,
			},
			{
				Config: accZoneConfig(alias+"-2", ip, 6, `env = "acc"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.zone", plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.zone", tfjsonpath.New("uuid")),
				},
				Check: func(*terraform.State) error {
					m, err := c.GetMachine(context.Background(), accNode, id)
					if err != nil {
						return err
					}
					if m.Hostname == nil || *m.Hostname != alias+"-2-host" || m.DNSDomain == nil || *m.DNSDomain != "acc.example" {
						return fmt.Errorf("hostname %v, dns_domain %v", m.Hostname, m.DNSDomain)
					}
					if *m.Alias != alias+"-2" || *m.Quota != 6 || m.CustomerMetadata["env"] != "acc" || m.CustomerMetadata["role"] != "" {
						return fmt.Errorf("VM not updated: alias %s, quota %d, metadata %v", *m.Alias, *m.Quota, m.CustomerMetadata)
					}
					return nil
				},
			},
			{ResourceName: "smartos_machine.zone", ImportState: true, ImportStateVerify: true},
			{
				PreConfig: func() {
					err := c.UpdateMachine(context.Background(), accNode, id, smartos.MachineUpdate{
						Alias:               ptr("tampered"),
						SetCustomerMetadata: map[string]string{"terraform:ready": "yes"},
					})
					if err != nil {
						t.Fatal(err)
					}
				},
				Config: accZoneConfig(alias+"-2", ip, 6, `env = "acc"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.zone", plancheck.ResourceActionUpdate)},
				},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.zone", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.zone", tfjsonpath.New("alias"), knownvalue.StringExact(alias+"-2")),
					statecheck.ExpectKnownValue("smartos_machine.zone", tfjsonpath.New("metadata"), knownvalue.MapExact(map[string]knownvalue.Check{
						"ready": knownvalue.StringExact("yes"),
					})),
				},
			},
			{
				PreConfig: func() {
					if err := c.DeleteMachine(context.Background(), accNode, id); err != nil {
						t.Fatal(err)
					}
				},
				Config: accZoneConfig(alias+"-2", ip, 6, `env = "acc"`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction("smartos_machine.zone", plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

// TestAccMachineLX covers lx zones with and without kernel_version, and
// import, which must not turn the NIC's net0 into eth0.
func TestAccMachineLX(t *testing.T) {
	accPreCheck(t)
	t.Parallel()
	c := accClient(t)
	alias := "tf-acc-" + acctest.RandString(6)
	image := accEnv("SMARTOS_ACC_LX_IMAGE", "c5155873-e959-4dab-86a6-b8b5c69b082c")
	ipDefault, ipExplicit := accIP(t), accIP(t)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: accFactories(),
		CheckDestroy:             accCheckDestroyed(t, c),
		Steps: []resource.TestStep{
			{
				Config: accProviderBlock() + fmt.Sprintf(`
resource "smartos_machine" "lx_default" {
  node_name           = %[1]q
  alias               = "%[2]s-default"
  brand               = "lx"
  image_uuid          = %[3]q
  max_physical_memory = 256
  nics                = [%[4]s]
}

resource "smartos_machine" "lx_explicit" {
  node_name           = %[1]q
  alias               = "%[2]s-explicit"
  brand               = "lx"
  image_uuid          = %[3]q
  kernel_version      = "5.4.0"
  max_physical_memory = 256
  nics                = [%[5]s]
}
`, accNode, alias, image, accNIC(ipDefault), accNIC(ipExplicit)),
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("smartos_machine.lx_default", tfjsonpath.New("kernel_version"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue("smartos_machine.lx_explicit", tfjsonpath.New("kernel_version"), knownvalue.StringExact("5.4.0")),
					statecheck.ExpectKnownValue("smartos_machine.lx_default", tfjsonpath.New("nics").AtSliceIndex(0).AtMapKey("interface"), knownvalue.StringExact("net0")),
				},
			},
			{ResourceName: "smartos_machine.lx_default", ImportState: true, ImportStateVerify: true},
			{ResourceName: "smartos_machine.lx_explicit", ImportState: true, ImportStateVerify: true},
		},
	})
}

func accBhyveConfig(alias, ip string, ram, vcpus, flex int, extras bool) string {
	opts := ""
	if extras {
		opts = `
  bootrom          = "bios"
  bhyve_extra_opts = "-w"
  vnc_port         = 5909
  vnc_password     = "accpass1"`
	}
	if flex > 0 {
		opts += fmt.Sprintf("\n  flexible_disk_size = %d", flex)
	}
	return accProviderBlock() + fmt.Sprintf(`
resource "smartos_machine" "hvm" {
  node_name = %q
  alias     = %q
  brand     = "bhyve"
  dns_domain = "acc.example"
  ram       = %d
  vcpus     = %d
  disks = [
    { boot = true, image_uuid = %q, model = "virtio" },
    { size = 1024, model = "virtio" },
  ]
  nics = [%s]%s
}
`, accNode, alias, ram, vcpus, accEnv("SMARTOS_ACC_HVM_IMAGE", "87c41524-c567-43cd-a29a-485e194e2ab2"), accNIC(ip), opts)
}

// TestAccMachineBhyve covers an HVM with an image disk and a blank disk,
// the bhyve-only options, and in-place resizing: ram and vcpus must reboot
// the VM (seen in boot_timestamp) rather than replace it, while
// flexible_disk_size applies live. The node needs hardware virtualization
// (nested, when it is itself a VM).
func TestAccMachineBhyve(t *testing.T) {
	accPreCheck(t)
	if os.Getenv("SMARTOS_ACC_SKIP_HVM") != "" {
		t.Skip("SMARTOS_ACC_SKIP_HVM is set")
	}
	t.Parallel()
	c := accClient(t)
	alias := "tf-acc-" + acctest.RandString(6)
	ip := accIP(t)
	sameUUID := statecheck.CompareValue(compare.ValuesSame())
	update := plancheck.ExpectResourceAction("smartos_machine.hvm", plancheck.ResourceActionUpdate)
	var id, booted string

	get := func() (*smartos.Machine, error) { return c.GetMachine(context.Background(), accNode, id) }
	// rebooted checks whether the VM restarted since the last check.
	rebooted := func(want bool, check func(*smartos.Machine) error) resource.TestCheckFunc {
		return func(*terraform.State) error {
			m, err := get()
			if err != nil {
				return err
			}
			if m.State != "running" {
				return fmt.Errorf("VM is %q, not running", m.State)
			}
			if did := m.BootTimestamp != booted; did != want {
				return fmt.Errorf("rebooted = %v, want %v (boot_timestamp %s, was %s)", did, want, m.BootTimestamp, booted)
			}
			booted = m.BootTimestamp
			if check != nil {
				return check(m)
			}
			return nil
		}
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: accFactories(),
		CheckDestroy:             accCheckDestroyed(t, c),
		Steps: []resource.TestStep{
			{
				Config: accBhyveConfig(alias, ip, 1024, 1, 12288, true),
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.hvm", tfjsonpath.New("uuid")),
					statecheck.ExpectKnownValue("smartos_machine.hvm", tfjsonpath.New("disks").AtSliceIndex(0).AtMapKey("size"), knownvalue.NotNull()),
					statecheck.ExpectKnownValue("smartos_machine.hvm", tfjsonpath.New("disks").AtSliceIndex(1).AtMapKey("boot"), knownvalue.Bool(false)),
					statecheck.ExpectKnownValue("smartos_machine.hvm", tfjsonpath.New("nics").AtSliceIndex(0).AtMapKey("model"), knownvalue.StringExact("virtio")),
				},
				Check: func(s *terraform.State) (err error) {
					if id, err = accVMID(s, "smartos_machine.hvm"); err != nil {
						return err
					}
					m, err := get()
					if err != nil {
						return err
					}
					booted = m.BootTimestamp
					if m.DNSDomain == nil || *m.DNSDomain != "acc.example" || m.Autoboot == nil || !*m.Autoboot {
						return fmt.Errorf("dns_domain %v, autoboot %v", m.DNSDomain, m.Autoboot)
					}
					if m.State != "running" || *m.BhyveExtraOpts != "-w" || *m.VNCPort != 5909 || *m.VNCPassword != "accpass1" || *m.FlexibleDiskSize != 12288 {
						return fmt.Errorf("created as %+v", m)
					}
					return nil
				},
			},
			{
				Config:           accBhyveConfig(alias, ip, 2048, 2, 12288, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				ConfigStateChecks: []statecheck.StateCheck{
					sameUUID.AddStateValue("smartos_machine.hvm", tfjsonpath.New("uuid")),
				},
				Check: rebooted(true, func(m *smartos.Machine) error {
					if *m.RAM != 2048 || *m.VCPUs != 2 {
						return fmt.Errorf("not resized: ram %d, vcpus %d", *m.RAM, *m.VCPUs)
					}
					return nil
				}),
			},
			{
				Config:           accBhyveConfig(alias, ip, 2048, 2, 16384, true),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				Check: rebooted(false, func(m *smartos.Machine) error {
					if *m.FlexibleDiskSize != 16384 {
						return fmt.Errorf("flexible_disk_size %d", *m.FlexibleDiskSize)
					}
					return nil
				}),
			},
			{
				Config:           accBhyveConfig(alias, ip, 2048, 2, 0, false),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{update}},
				Check: rebooted(true, func(m *smartos.Machine) error {
					if m.BhyveExtraOpts != nil || m.VNCPort != nil || m.VNCPassword != nil || m.FlexibleDiskSize != nil || m.Bootrom == nil || *m.Bootrom != "bios" {
						return fmt.Errorf("options not cleared: %+v", m)
					}
					return nil
				}),
			},
			{
				Config: accBhyveConfig(alias, ip, 2048, 2, 16384, true),
			},
			{ResourceName: "smartos_machine.hvm", ImportState: true, ImportStateVerify: true, ImportStateVerifyIgnore: []string{"bootrom"}},
		},
	})
}

func ptr[T any](v T) *T { return &v }

// A NoCloud image: vmadm sets its uefi bootrom and adds a CIDATA disk, and
// neither may show up as drift, after create or after import.
func TestAccMachineNoCloud(t *testing.T) {
	accPreCheck(t)
	if os.Getenv("SMARTOS_ACC_SKIP_HVM") != "" {
		t.Skip("SMARTOS_ACC_SKIP_HVM is set")
	}
	t.Parallel()
	c := accClient(t)
	alias := "tf-acc-" + acctest.RandString(6)
	config := accProviderBlock() + fmt.Sprintf(`
resource "smartos_machine" "nocloud" {
  node_name = %q
  alias     = %q
  brand     = "bhyve"
  ram       = 1024
  disks     = [{ boot = true, image_uuid = %q }]
  nics      = [%s]
  customer_metadata = {
    "cloud-init:user-data" = "#cloud-config\n{}\n"
  }
}
`, accNode, alias, accEnv("SMARTOS_ACC_NOCLOUD_IMAGE", "95766d4b-a225-4755-b630-1eae6b34b447"), accNIC(accIP(t)))

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: accFactories(),
		CheckDestroy:             accCheckDestroyed(t, c),
		Steps: []resource.TestStep{
			{
				Config: config,
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownValue("smartos_machine.nocloud", tfjsonpath.New("disks"), knownvalue.ListSizeExact(1)),
					statecheck.ExpectKnownValue("smartos_machine.nocloud", tfjsonpath.New("disks").AtSliceIndex(0).AtMapKey("model"), knownvalue.StringExact("virtio")),
					statecheck.ExpectKnownValue("smartos_machine.nocloud", tfjsonpath.New("bootrom"), knownvalue.Null()),
				},
				Check: func(s *terraform.State) error {
					id, err := accVMID(s, "smartos_machine.nocloud")
					if err != nil {
						return err
					}
					m, err := c.GetMachine(context.Background(), accNode, id)
					if err != nil {
						return err
					}
					if path, _ := m.InternalMetadata[smartos.NoCloudPathKey].(string); path == "" {
						return fmt.Errorf("vmadm added no NoCloud disk")
					}
					if m.Bootrom == nil || *m.Bootrom != "uefi" {
						return fmt.Errorf("bootrom %v, want uefi from the image", m.Bootrom)
					}
					return nil
				},
			},
			{ResourceName: "smartos_machine.nocloud", ImportState: true, ImportStateVerify: true},
		},
	})
}
