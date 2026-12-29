package pool

import (
	"testing"
	"time"
)

func TestPolicyAndPricing(t *testing.T) {
	unsafe := Default
	unsafe.Mode = "trusted"
	unsafe.AllowBusy = true
	if unsafe.Validate() == nil {
		t.Fatal("owner busy override disabled strict isolation")
	}
	unsafe.Mode = ""
	if err := unsafe.Validate(); err != nil {
		t.Fatal("old host policy should default to strict", err)
	}
	if Default.Validate() != nil {
		t.Fatal("bad defaults")
	}
	p := Default
	p.Slots = 3
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	cpu, mem := p.PerSlot()
	if cpu*3 > p.CPU || mem*3 > p.Memory {
		t.Fatal("round up exceeds pool budget")
	}
	if Default.Cost(1, time.Second) != 8 || Default.Cost(65537, time.Second) != 9 || Default.Cost(1, 2*time.Second) <= Default.Cost(1, time.Second) {
		t.Fatal("bad pricing")
	}
	if Default.Cost(1, time.Hour) != Default.Cost(1, 45*time.Second) {
		t.Fatal("exceeded reservation")
	}
	p.Slots = 0
	if p.Validate() == nil {
		t.Fatal("accepted zero slots")
	}
}
