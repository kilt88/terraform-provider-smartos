package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
	"github.com/kilt88/terraform-provider-smartos/internal/smartos/smartostest"
)

func TestWarnNestedHVM(t *testing.T) {
	ctx := context.Background()
	const debianImage = "0af17cba-b834-4c42-bc8a-35d0b53392cc"
	machine := func(brand string, images ...string) machineModel {
		var disks []diskModel
		for i, img := range images {
			disks = append(disks, diskModel{
				Boot: types.BoolValue(i == 0), Compression: types.StringNull(), ImageUUID: types.StringValue(img),
				ImageSize: types.Int64Null(), Model: types.StringNull(), Size: types.Int64Null(),
			})
		}
		list := types.ListNull(types.ObjectType{AttrTypes: diskAttrTypes})
		if disks != nil {
			var d diag.Diagnostics
			list, d = types.ListValueFrom(ctx, types.ObjectType{AttrTypes: diskAttrTypes}, disks)
			if d.HasError() {
				t.Fatal(d)
			}
		}
		return machineModel{NodeName: types.StringValue("gz1"), Brand: types.StringValue(brand), Disks: list}
	}

	for _, tc := range []struct {
		name   string
		nested bool
		plan   machineModel
		warn   bool
	}{
		{"ubuntu bhyve on a nested node", true, machine("bhyve", hvmImage), true},
		{"ubuntu bhyve on bare metal", false, machine("bhyve", hvmImage), false},
		{"debian bhyve on a nested node", true, machine("bhyve", debianImage), true},
		{"zone on a nested node", true, machine("joyent"), false},
		{"lx zone on a nested node", true, machine("lx"), false},
		{"bhyve without an image", true, machine("bhyve"), true},
		{"image unknown to the node", true, machine("bhyve", "00000000-0000-0000-0000-000000000000"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFake()
			fake.AddAvailableImage("gz1", smartostest.Image{UUID: debianImage, Name: "debian-12", Version: "20250403"})
			if tc.nested {
				fake.Nodes["gz1"].Sysinfo = map[string]any{"Manufacturer": "QEMU", "Product": "Standard PC (Q35 + ICH9, 2009)"}
			}
			r := &machineResource{client: &smartos.Client{Runner: fake}}
			var diags diag.Diagnostics
			r.warnNestedHVM(ctx, tc.plan, &diags)
			if diags.HasError() {
				t.Fatalf("errors: %v", diags)
			}
			got := diags.WarningsCount() > 0
			if got != tc.warn {
				t.Fatalf("warning = %v, want %v: %v", got, tc.warn, diags)
			}
			if got && !strings.Contains(diags[0].Detail(), "QEMU/KVM") {
				t.Errorf("warning does not name the hypervisor: %s", diags[0].Detail())
			}
			if got && tc.name == "ubuntu bhyve on a nested node" && !strings.Contains(diags[0].Detail(), "This ubuntu-24.04 guest") {
				t.Errorf("warning does not name the image: %s", diags[0].Detail())
			}
		})
	}
}
