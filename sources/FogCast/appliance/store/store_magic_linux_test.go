package appliance

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestStatfsValuesMatchLinux(t *testing.T) {
	if msdosSuperMagic != unix.MSDOS_SUPER_MAGIC || tmpfsMagic != unix.TMPFS_MAGIC ||
		ramfsMagic != unix.RAMFS_MAGIC || stRdonly != unix.ST_RDONLY {
		t.Fatal("statfs values differ from x/sys/unix")
	}
}
