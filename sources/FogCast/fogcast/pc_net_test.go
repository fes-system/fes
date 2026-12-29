package fogcast

import (
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestServiceNetSettings(t *testing.T) {
	svc := &Service{}
	if got := svc.NetSettings(); got.Mode != "off" {
		t.Fatalf("default mode = %q, want off", got.Mode)
	}
	updated, err := svc.SetNetSettings(protocol.NetSettings{Mode: "nat", Mac: "02:FE:53:01:02:03"})
	if err != nil {
		t.Fatalf("SetNetSettings: %v", err)
	}
	if updated.Mode != "nat" || updated.Mac != "02:fe:53:01:02:03" {
		t.Fatalf("unexpected updated: %+v", updated)
	}
	var b protocol.LibraryMachineBinding
	svc.prepareLaunchNet(&b)
	if b.Net == nil || *b.Net != updated {
		t.Fatalf("prepareLaunchNet got %+v, want %+v", b.Net, updated)
	}
	if _, err := svc.SetNetSettings(protocol.NetSettings{Mode: "bad"}); err == nil {
		t.Fatal("expected error for invalid mode")
	}
	if _, err := svc.SetNetSettings(protocol.NetSettings{Mode: "off"}); err != nil {
		t.Fatalf("reset off: %v", err)
	}
	svc.prepareLaunchNet(&b)
	if b.Net != nil {
		t.Fatalf("expected nil binding.Net when off, got %+v", b.Net)
	}
}
