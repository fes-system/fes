package fogcast

import (
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/protocol"
)

func TestShelfNoticeNamesEmptyMissingAndOfflineShelves(t *testing.T) {
	online := catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "sms-main", System: protocol.SystemSMS}}}
	offline := catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "sms-main", System: protocol.SystemSMS, Offline: true}}}
	ready := catalog.ShelfCounts{Total: 1, User: 1, Online: 1}
	saved := catalog.ShelfCounts{Total: 1, User: 1}
	builtin := catalog.ShelfCounts{Total: 1}

	if got := shelfNotice(online, ready); got != "" {
		t.Fatalf("ready shelf notice = %q", got)
	}
	if got := shelfNotice(online, catalog.ShelfCounts{}); got != ShelfEmpty {
		t.Fatalf("empty shelf notice = %q", got)
	}
	if got := shelfNotice(online, builtin); got != "" {
		t.Fatalf("builtin-only notice = %q", got)
	}
	if got := shelfNotice(offline, catalog.ShelfCounts{}); got != ShelfMissing {
		t.Fatalf("missing content notice = %q", got)
	}
	if got := shelfNotice(offline, catalog.ShelfCounts{Total: 2, User: 1}); got != ShelfOffline {
		t.Fatalf("offline saved notice = %q", got)
	}
	if got := shelfNotice(online, saved); got != ShelfOffline {
		t.Fatalf("saved rows offline notice = %q", got)
	}
	mixed := catalog.ScanReport{Roots: []catalog.RootReport{{RootID: "sms-main", Offline: true}, {RootID: "snes-main"}}}
	if got := shelfNotice(mixed, ready); got != "" {
		t.Fatalf("partial offline with a ready title notice = %q", got)
	}
}
