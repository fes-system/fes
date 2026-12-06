package hostapi

import (
	"github.com/DeanoC/FogCast/protocol"
	"testing"
)

func TestInputUsesPackageIdentityWhenObservedCoreNameDiffers(t *testing.T) {
	observed := "MegaDrive"
	status := protocol.Status{
		ObservedCore: &observed,
		CorePackage:  &protocol.CorePackageStatus{CoreID: "mister.megadrive"},
	}
	if got := sessionCore(status); got != status.CorePackage.CoreID {
		t.Fatalf("input binding used %q, want package ID %q", got, status.CorePackage.CoreID)
	}
}
