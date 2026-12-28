package rooms

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// The rooms are part of fogcast-tenfoot, and the system image build refuses
// every file with text such as "secret =" in it, because that could be a real
// one. Room code must not look like one, or no image can be built.
func TestRoomsAndTheImageSecretScan(t *testing.T) {
	scanner, err := filepath.Abs("../../../../image/scripts/scan-target-image-secrets.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{"examples", "stdlib"} {
		if out, err := exec.Command("sh", scanner, root).CombinedOutput(); err != nil {
			t.Errorf("the image build would refuse the rooms in %s: %v\n%s", root, err, out)
		}
	}
}
