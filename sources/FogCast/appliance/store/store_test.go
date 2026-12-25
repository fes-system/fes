package appliance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	release "github.com/fes-system/fes/sources/software/appliance"
	"golang.org/x/sys/unix"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

func manifest(b []byte) release.Manifest {
	return release.Manifest{Format: 1, Board: release.Board, BootABI: release.BootABI, Version: "v1", KernelSHA256: strings.Repeat("a", 64), ImageSHA256: fmt.Sprintf("%x", sha256.Sum256(b)), ImageSize: int64(len(b)), FESRevision: strings.Repeat("b", 40), FogCastRevision: strings.Repeat("c", 40), RuntimeRevision: strings.Repeat("d", 40)}
}
func fixture(t *testing.T) (*Store, release.Manifest, []byte) {
	t.Helper()
	b := make([]byte, 4096)
	b[1080] = 0x53
	b[1081] = 0xef
	b[1120] = 0x40
	m := manifest(b)
	s, e := New(t.TempDir(), m)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(b)); e != nil {
		t.Fatal(e)
	}
	return s, m, b
}
func candidate(t *testing.T, s *Store, b []byte) release.Manifest {
	t.Helper()
	b = bytes.Clone(b)
	b[0]++
	m := manifest(b)
	if e := s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(b)); e != nil {
		t.Fatal(e)
	}
	return m
}
func TestConfirmClearsMatchingBootTicketOnly(t *testing.T) {
	s, _, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("boot-a"); err != nil {
		t.Fatal(err)
	}
	write := func(bootID, image string, trial bool) {
		t.Helper()
		body := fmt.Sprintf("{\"boot_id\":%q,\"image_sha256\":%q,\"trial\":%t}\n", bootID, image, trial)
		if err := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func() bootTicket {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(s.root, "boot.json"))
		if err != nil {
			t.Fatal(err)
		}
		var ticket bootTicket
		if err := json.Unmarshal(raw, &ticket); err != nil {
			t.Fatal(err)
		}
		return ticket
	}
	other := strings.Repeat("ab", 32)
	write("other-boot", m.ImageSHA256, true)
	if err := s.Confirm("boot-a", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if got := read(); !got.Trial || got.BootID != "other-boot" || got.ImageSHA256 != m.ImageSHA256 {
		t.Fatalf("unrelated ticket changed: %+v", got)
	}
	// State is already confirmed. A later matching ticket, such as one left
	// behind by an interrupted rewrite, is cleared by the idempotent confirm.
	write("boot-a", other, true)
	if err := s.Confirm("boot-a", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if got := read(); !got.Trial || got.BootID != "boot-a" || got.ImageSHA256 != other {
		t.Fatalf("other image ticket changed: %+v", got)
	}
	write("boot-a", m.ImageSHA256, true)
	if err := s.Confirm("boot-a", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Trial || got.BootID != "boot-a" || got.ImageSHA256 != m.ImageSHA256 {
		t.Fatalf("confirmed ticket = %+v", got)
	}
	if err := s.Confirm("boot-a", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Trial {
		t.Fatal("retry restored trial")
	}
}

func TestTrialConsumptionAndConfirmation(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if e := s.Activate(m.ImageSHA256); e != nil {
		t.Fatal(e)
	}
	sel, e := s.BeginBoot("boot-a")
	if e != nil || !sel.Trial || sel.Manifest.ImageSHA256 != m.ImageSHA256 {
		t.Fatalf("trial %+v %v", sel, e)
	}
	if _, e = s.BeginBoot("boot-a"); e == nil {
		t.Fatal("trial replay accepted")
	}
	if e = s.Confirm("stale", m.ImageSHA256); e == nil {
		t.Fatal("stale confirmation accepted")
	}
	if e = s.Confirm("boot-a", f.ImageSHA256); e == nil {
		t.Fatal("wrong image confirmed")
	}
	if e = s.Confirm("boot-a", m.ImageSHA256); e != nil {
		t.Fatal(e)
	}
	if e = s.Confirm("boot-a", m.ImageSHA256); e != nil {
		t.Fatal("confirmation retry", e)
	}
	st, e := s.Status()
	if e != nil || st.Good != m.ImageSHA256 || st.Previous != f.ImageSHA256 || st.TrialImage != "" {
		t.Fatalf("status %+v %v", st, e)
	}
	if e = s.Rollback(); e != nil {
		t.Fatal(e)
	}
	sel, e = s.BeginBoot("boot-b")
	if e != nil || !sel.Trial || sel.Manifest.ImageSHA256 != f.ImageSHA256 {
		t.Fatalf("rollback %+v %v", sel, e)
	}
	sel, e = s.BeginBoot("boot-c")
	if e != nil || sel.Trial || sel.Manifest.ImageSHA256 != m.ImageSHA256 {
		t.Fatalf("fallback %+v %v", sel, e)
	}
	if e = s.Confirm("boot-b", f.ImageSHA256); e == nil {
		t.Fatal("old boot confirmation accepted")
	}
}

func TestVisibleConfirmationRequiresSuccessfulPersistenceBeforeGuardAccepts(t *testing.T) {
	s, _, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("trial-boot"); err != nil {
		t.Fatal(err)
	}
	// A directory-fsync failure happens AFTER rename made confirmed state
	// visible. The reader must establish durability itself before disarming.
	s.syncDirectory = func(string) error { return unix.EIO }
	if err := s.Confirm("trial-boot", m.ImageSHA256); !errors.Is(err, unix.EIO) || errors.Is(err, ErrBootTicketRewrite) {
		t.Fatalf("missing injected fsync failure: %v", err)
	}
	st, err := s.Status()
	if err != nil || st.ConfirmedImage != m.ImageSHA256 {
		t.Fatalf("fault did not reach post-rename state: %+v %v", st, err)
	}
	if ok, err := s.ConfirmedContext(context.Background(), "trial-boot", m.ImageSHA256); ok || !errors.Is(err, unix.EIO) {
		t.Fatalf("guard accepted undurable confirmation: %v %v", ok, err)
	}
	if err := s.Confirm("trial-boot", m.ImageSHA256); !errors.Is(err, unix.EIO) {
		t.Fatalf("retry skipped durability: %v", err)
	}
	s.syncDirectory = syncDir
	if ok, err := s.ConfirmedContext(context.Background(), "trial-boot", m.ImageSHA256); !ok || err != nil {
		t.Fatalf("guard could not establish durability: %v %v", ok, err)
	}
	if err := s.Confirm("trial-boot", m.ImageSHA256); err != nil {
		t.Fatalf("durable retry failed: %v", err)
	}
}

func TestBootTicketRewriteFailurePreservesDurableConfirmation(t *testing.T) {
	s, _, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("boot-a"); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("{\"boot_id\":%q,\"image_sha256\":%q,\"trial\":true}\n", "boot-a", m.ImageSHA256)
	ticketPath := filepath.Join(s.root, "boot.json")
	if err := os.WriteFile(ticketPath, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	// The state file is written. Later boot.json temp files fail the way
	// a full FAT fails CreateTemp's successor: the rename never happens.
	tempFiles := map[string]bool{}
	s.syncFile = func(f *os.File) error {
		if strings.Contains(f.Name(), ".write-") {
			tempFiles[f.Name()] = true
			if len(tempFiles) > 1 {
				return unix.ENOSPC
			}
		}
		return f.Sync()
	}
	err := s.Confirm("boot-a", m.ImageSHA256)
	if !errors.Is(err, ErrBootTicketRewrite) || !errors.Is(err, unix.ENOSPC) {
		t.Fatalf("confirm error = %v", err)
	}
	raw, err := os.ReadFile(ticketPath)
	if err != nil || string(raw) != body {
		t.Fatalf("ticket changed: %q %v", raw, err)
	}
	st, err := s.Status()
	if err != nil || st.Good != m.ImageSHA256 || st.ConfirmedImage != m.ImageSHA256 || st.TrialImage != "" || st.ConfirmedBootID != "boot-a" {
		t.Fatalf("status %+v %v", st, err)
	}
	ok, err := s.ConfirmedContext(context.Background(), "boot-a", m.ImageSHA256)
	if !ok || err != nil {
		t.Fatalf("watchdog boundary = %v %v", ok, err)
	}
	if err = s.Confirm("boot-a", m.ImageSHA256); !errors.Is(err, ErrBootTicketRewrite) || !errors.Is(err, unix.ENOSPC) {
		t.Fatalf("second rewrite error = %v", err)
	}
	raw, err = os.ReadFile(ticketPath)
	if err != nil || string(raw) != body {
		t.Fatalf("second rewrite changed ticket: %q %v", raw, err)
	}
	s.syncFile = (*os.File).Sync
	if err = s.Confirm("boot-a", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(ticketPath)
	if err != nil {
		t.Fatal(err)
	}
	var ticket bootTicket
	if err = json.Unmarshal(raw, &ticket); err != nil || ticket.Trial || ticket.BootID != "boot-a" || ticket.ImageSHA256 != m.ImageSHA256 {
		t.Fatalf("repaired ticket = %s %v", raw, err)
	}
}

func TestAtomicWriteSyncsTheFileAgainUnderItsFinalName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	var seen []string
	look := func() {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, string(body))
	}
	syncFile := func(f *os.File) error { look(); return f.Sync() }
	syncDirectory := func(dir string) error { look(); return syncDir(dir) }
	if err := atomicWriteWithSync(path, []byte("new"), syncFile, syncDirectory); err != nil {
		t.Fatal(err)
	}
	// Before the rename, after it, and the directory last.
	if want := []string{"old", "new", "new"}; !slices.Equal(seen, want) {
		t.Fatalf("contents at each sync = %q, want %q", seen, want)
	}
}

func TestConfirmedContextRequiresExactIdentityAndStateFileSync(t *testing.T) {
	s, _, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("trial-boot"); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.ConfirmedContext(context.Background(), "trial-boot", m.ImageSHA256); ok || err != nil {
		t.Fatalf("unconfirmed trial accepted: %v %v", ok, err)
	}
	if err := s.Confirm("trial-boot", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][2]string{{"stale", m.ImageSHA256}, {"trial-boot", strings.Repeat("0", 64)}} {
		if ok, err := s.ConfirmedContext(context.Background(), ids[0], ids[1]); ok || err != nil {
			t.Fatalf("wrong identity accepted: %v %v", ok, err)
		}
	}
	s.syncFile = func(*os.File) error { return unix.EIO }
	if ok, err := s.ConfirmedContext(context.Background(), "trial-boot", m.ImageSHA256); ok || !errors.Is(err, unix.EIO) {
		t.Fatalf("state file sync failure accepted: %v %v", ok, err)
	}
}

func TestSplashPublicationIsTheWatchdogBoundary(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("trial-boot"); err != nil {
		t.Fatal(err)
	}
	if err := s.CompleteSplashContext(context.Background(), "trial-boot", m.ImageSHA256); err == nil {
		t.Fatal("splash completion accepted before the trial was known-good")
	}
	if err := s.AcceptTrialContext(context.Background(), "trial-boot", f.ImageSHA256); err == nil {
		t.Fatal("wrong image accepted")
	}
	if err := s.AcceptTrialContext(context.Background(), "trial-boot", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status()
	if err != nil || st.Good != m.ImageSHA256 || st.Previous != f.ImageSHA256 || st.TrialImage != "" || st.ConfirmedImage != "" {
		t.Fatalf("accepted trial recorded watchdog confirmation: %+v %v", st, err)
	}
	ok, err := s.ConfirmedContext(context.Background(), "trial-boot", m.ImageSHA256)
	if ok || err != nil {
		t.Fatalf("watchdog disarmed before splash publication: %v %v", ok, err)
	}
	pending, err := s.SplashPendingContext(context.Background(), "trial-boot", m.ImageSHA256)
	if !pending || err != nil {
		t.Fatalf("accepted trial is not waiting for its splash: %v %v", pending, err)
	}
	if err = s.AcceptTrialContext(context.Background(), "trial-boot", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if err = s.CompleteSplashContext(context.Background(), "trial-boot", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	ok, err = s.ConfirmedContext(context.Background(), "trial-boot", m.ImageSHA256)
	if !ok || err != nil {
		t.Fatalf("watchdog did not observe splash publication: %v %v", ok, err)
	}
	pending, err = s.SplashPendingContext(context.Background(), "trial-boot", m.ImageSHA256)
	if pending || err != nil {
		t.Fatalf("splash still pending after publication: %v %v", pending, err)
	}
	if err = s.CompleteSplashContext(context.Background(), "trial-boot", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
}

func TestRejectedTrialDoesNotBlockNewUpdateOrReplayInSameBoot(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("trial-boot"); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][2]string{{"stale", m.ImageSHA256}, {"trial-boot", f.ImageSHA256}} {
		if err := s.RejectTrialContext(context.Background(), ids[0], ids[1]); err == nil {
			t.Fatal("wrong attempt rejected")
		}
	}
	if err := s.RejectTrialContext(context.Background(), "trial-boot", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status()
	if err != nil || st.Good != f.ImageSHA256 || st.TrialImage != "" || st.Pending != "" || st.ConfirmedImage != "" {
		t.Fatalf("fallback state incorrect: %+v %v", st, err)
	}
	if _, err := s.BeginBoot("trial-boot"); err == nil {
		t.Fatal("rejected trial replayed in same boot")
	}
	if err := s.Confirm("trial-boot", m.ImageSHA256); err == nil {
		t.Fatal("rejected trial later confirmed")
	}
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatalf("fallback left updates blocked: %v", err)
	}
}

func TestRejectionSyncFailureMustBeReportedToBootstrap(t *testing.T) {
	s, _, b := fixture(t)
	m := candidate(t, s, b)
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("trial-boot"); err != nil {
		t.Fatal(err)
	}
	s.syncDirectory = func(string) error { return unix.EIO }
	if err := s.RejectTrialContext(context.Background(), "trial-boot", m.ImageSHA256); !errors.Is(err, unix.EIO) {
		t.Fatalf("bootstrap was told uncertain rejection succeeded: %v", err)
	}
}

func TestRecordedFactoryFallbackBecomesNextUpdatesActualPrevious(t *testing.T) {
	s, f, b := fixture(t)
	bad := candidate(t, s, b)
	if err := s.Activate(bad.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("first"); err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm("first", bad.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	path, _ := s.ImagePath(bad.ImageSHA256)
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	sel, err := s.BeginBoot("fallback")
	if err != nil || sel.Trial || sel.Manifest.ImageSHA256 != f.ImageSHA256 {
		t.Fatalf("factory not selected: %+v %v", sel, err)
	}
	if err := s.RecordFallbackContext(context.Background(), "fallback", f.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	st, err := s.Status()
	if err != nil || st.Good != f.ImageSHA256 || st.Previous != "" {
		t.Fatalf("invalid known-good retained: %+v %v", st, err)
	}
	b = bytes.Clone(b)
	b[0] = 10
	next := candidate(t, s, b)
	if err := s.Activate(next.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("next"); err != nil {
		t.Fatal(err)
	}
	if err := s.Confirm("next", next.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	st, err = s.Status()
	if err != nil || st.Previous != f.ImageSHA256 {
		t.Fatalf("rollback does not select actual preceding factory: %+v %v", st, err)
	}
}

func TestFallbackRecordRejectsWrongBootUnselectedImageAndActiveTrial(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if _, err := s.BeginBoot("good"); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][2]string{{"wrong", f.ImageSHA256}, {"good", m.ImageSHA256}} {
		if err := s.RecordFallbackContext(context.Background(), ids[0], ids[1]); err == nil {
			t.Fatal("unprepared or wrong-boot fallback accepted")
		}
	}
	if err := s.RecordFallbackContext(context.Background(), "good", f.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if err := s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BeginBoot("trial"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFallbackContext(context.Background(), "trial", f.ImageSHA256); err == nil {
		t.Fatal("fallback silently erased consumed trial")
	}
	if err := s.RejectTrialContext(context.Background(), "trial", m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFallbackContext(context.Background(), "trial", f.ImageSHA256); err != nil {
		t.Fatal(err)
	}
}

func TestFallbackPreservesCorruptEvidenceAndReportsFailedSync(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if _, err := s.BeginBoot("good"); err != nil {
		t.Fatal(err)
	}
	s.syncDirectory = func(string) error { return unix.EIO }
	if err := s.RecordFallbackContext(context.Background(), "good", f.ImageSHA256); !errors.Is(err, unix.EIO) {
		t.Fatalf("fallback durability failure hidden: %v", err)
	}
	path := filepath.Join(s.root, "state.json")
	corrupt := []byte("torn-state-evidence")
	if err := os.WriteFile(path, corrupt, 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFallbackContext(context.Background(), "recovery", f.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordFallbackContext(context.Background(), "recovery", m.ImageSHA256); err == nil {
		t.Fatal("nonfactory accepted with corrupt state")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, corrupt) {
		t.Fatalf("corrupt evidence overwritten: %q %v", got, err)
	}
}

func TestLeaseCancellationCannotSelectOrConfirmAfterWaitingForStore(t *testing.T) {
	s, factory, b := fixture(t)
	m := candidate(t, s, b)
	unlock, err := s.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err = s.ActivateContext(ctx, m.ImageSHA256); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("activation: %v", err)
	}
	unlock()
	st, _ := s.Status()
	if st.Pending != "" {
		t.Fatal("canceled owner selected a pending image")
	}
	if err = s.Activate(m.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BeginBoot("new-boot"); err != nil {
		t.Fatal(err)
	}
	if err = s.ConfirmContext(ctx, "new-boot", m.ImageSHA256); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("confirmation: %v", err)
	}
	st, _ = s.Status()
	if st.Good != factory.ImageSHA256 || st.TrialImage != m.ImageSHA256 {
		t.Fatal("canceled owner confirmed trial")
	}
}
func TestRejectedUploadsLeaveSelectionAndImages(t *testing.T) {
	s, f, b := fixture(t)
	before, e := s.Status()
	if e != nil {
		t.Fatal(e)
	}
	bad := bytes.Clone(b)
	bad[0]++
	m := manifest(bad)
	for _, payload := range [][]byte{bad[:100], append(bytes.Clone(bad), 0), b} {
		if e = s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(payload)); e == nil {
			t.Fatal("bad upload accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e = s.Stage(ctx, m, m.ImageSize, bytes.NewReader(bad)); e == nil {
		t.Fatal("canceled accepted")
	}
	bad[1080] = 0
	m = manifest(bad)
	if e = s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(bad)); e == nil {
		t.Fatal("non ext4 accepted")
	}
	after, e := s.Status()
	if e != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("selection changed %+v -> %+v %v", before, after, e)
	}
	if _, e = s.Verify(f.ImageSHA256); e != nil {
		t.Fatal("factory changed", e)
	}
	files, e := os.ReadDir(filepath.Join(s.root, "images"))
	if e != nil {
		t.Fatal(e)
	}
	if len(files) != 1 {
		t.Fatalf("unexpected files %v", files)
	}
}
func TestCorruptStateFallsBackToFactory(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if e := s.Activate(m.ImageSHA256); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(s.root, "state.json"), []byte(`{"payload":`), 0600); e != nil {
		t.Fatal(e)
	}
	st, e := s.Status()
	if e != nil || !st.Corrupt || st.Good != f.ImageSHA256 {
		t.Fatalf("corrupt status %+v %v", st, e)
	}
	sel, e := s.BeginBoot("new-boot")
	if e != nil || sel.Trial || sel.Manifest.ImageSHA256 != f.ImageSHA256 {
		t.Fatalf("fallback %+v %v", sel, e)
	}
	if e = s.Activate(m.ImageSHA256); e == nil {
		t.Fatal("corrupt state mutated")
	}
}

func TestPublicationFailureCanResumeWithoutImageOverwrite(t *testing.T) {
	s, _, b := fixture(t)
	b = bytes.Clone(b)
	b[0] = 7
	m := manifest(b)
	dest := filepath.Join(s.root, "manifests", m.ImageSHA256+".json")
	if e := os.Mkdir(dest, 0700); e != nil {
		t.Fatal(e)
	}
	if e := s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(b)); e == nil {
		t.Fatal("manifest publication failure ignored")
	}
	path, _ := s.ImagePath(m.ImageSHA256)
	before, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(dest); e != nil {
		t.Fatal(e)
	}
	if e = s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(b)); e != nil {
		t.Fatal("could not repair interrupted publication:", e)
	}
	after, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	if !os.SameFile(before, after) {
		t.Fatal("immutable image replaced")
	}
}
func TestExt2IsNotAcceptedAsExt4(t *testing.T) {
	s, _, b := fixture(t)
	b = bytes.Clone(b)
	b[1120] = 0
	m := manifest(b)
	if e := s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(b)); e == nil {
		t.Fatal("ext2 filesystem accepted")
	}
}
func TestStateWriteFailureDoesNotSelectCandidate(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if e := os.Mkdir(filepath.Join(s.root, "state.json"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := s.Activate(m.ImageSHA256); e == nil {
		t.Fatal("state storage error ignored")
	}
	if e := os.Remove(filepath.Join(s.root, "state.json")); e != nil {
		t.Fatal(e)
	}
	st, e := s.Status()
	if e != nil || st.Good != f.ImageSHA256 || st.Pending != "" {
		t.Fatalf("state changed %+v %v", st, e)
	}
}
func TestConsumedStateSurvivesReopenAndInvalidGoodUsesFactory(t *testing.T) {
	s, f, b := fixture(t)
	m := candidate(t, s, b)
	if e := s.Activate(m.ImageSHA256); e != nil {
		t.Fatal(e)
	}
	if _, e := s.BeginBoot("first"); e != nil {
		t.Fatal(e)
	}
	reopened, e := New(s.root, f)
	if e != nil {
		t.Fatal(e)
	}
	sel, e := reopened.BeginBoot("second")
	if e != nil || sel.Trial || sel.Manifest.ImageSHA256 != f.ImageSHA256 {
		t.Fatalf("restart fallback %+v %v", sel, e)
	}
	if e = s.Activate(m.ImageSHA256); e != nil {
		t.Fatal(e)
	}
	if _, e = s.BeginBoot("third"); e != nil {
		t.Fatal(e)
	}
	if e = s.Confirm("third", m.ImageSHA256); e != nil {
		t.Fatal(e)
	}
	st, e := s.Status()
	if e != nil || st.ConfirmedBootID != "third" || st.ConfirmedImage != m.ImageSHA256 {
		t.Fatalf("confirmation evidence %+v %v", st, e)
	}
	p, _ := s.ImagePath(m.ImageSHA256)
	if e = os.WriteFile(p, []byte("corrupt"), 0600); e != nil {
		t.Fatal(e)
	}
	sel, e = s.BeginBoot("fourth")
	if e != nil || sel.Trial || sel.Manifest.ImageSHA256 != f.ImageSHA256 {
		t.Fatalf("corrupt good fallback %+v %v", sel, e)
	}
}
func TestContextStatusCancelsWhileAnotherHandleOwnsLock(t *testing.T) {
	s, _, _ := fixture(t)
	unlock, e := s.lock(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	defer unlock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = s.StatusContext(ctx); e != context.Canceled {
		t.Fatalf("status ignored cancellation: %v", e)
	}
}

func TestChecksummedStateStillRejectsUnknownAndDuplicateFields(t *testing.T) {
	for _, extra := range []string{`,"unknown":1}`, `,"good":"` + strings.Repeat("a", 64) + `"}`} {
		t.Run(extra, func(t *testing.T) {
			s, f, b := fixture(t)
			m := candidate(t, s, b)
			if e := s.Activate(m.ImageSHA256); e != nil {
				t.Fatal(e)
			}
			path := filepath.Join(s.root, "state.json")
			raw, e := os.ReadFile(path)
			if e != nil {
				t.Fatal(e)
			}
			var env envelope
			if e = json.Unmarshal(raw, &env); e != nil {
				t.Fatal(e)
			}
			env.Payload = append(bytes.TrimSuffix(env.Payload, []byte("}")), []byte(extra)...)
			env.SHA256 = fmt.Sprintf("%x", sha256.Sum256(env.Payload))
			raw, e = json.Marshal(env)
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(path, raw, 0600); e != nil {
				t.Fatal(e)
			}
			st, e := s.Status()
			if e != nil || !st.Corrupt || st.Good != f.ImageSHA256 {
				t.Fatalf("semantically malformed state accepted: %+v %v", st, e)
			}
		})
	}
}
func TestPartialFilesystemWriteFailureLeavesSelection(t *testing.T) {
	if os.Getenv("FOGCAST_STORE_WRITE_FAILURE_CHILD") == "1" {
		s, f, b := fixture(t)
		b = bytes.Clone(b)
		b[0] = 9
		m := manifest(b)
		var before unix.Rlimit
		if e := unix.Getrlimit(unix.RLIMIT_FSIZE, &before); e != nil {
			t.Fatal(e)
		}
		limited := before
		limited.Cur = 2048
		if e := unix.Setrlimit(unix.RLIMIT_FSIZE, &limited); e != nil {
			t.Fatal(e)
		}
		defer unix.Setrlimit(unix.RLIMIT_FSIZE, &before)
		if e := s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(b)); e == nil {
			t.Fatal("partial filesystem write accepted")
		}
		st, e := s.Status()
		if e != nil || st.Good != f.ImageSHA256 || st.Pending != "" {
			t.Fatalf("failed write changed state: %+v %v", st, e)
		}
		files, e := os.ReadDir(filepath.Join(s.root, "images"))
		if e != nil || len(files) != 1 {
			t.Fatalf("failed staging residue %v %v", files, e)
		}
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestPartialFilesystemWriteFailureLeavesSelection$")
	cmd.Env = append(os.Environ(), "FOGCAST_STORE_WRITE_FAILURE_CHILD=1")
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("storage failure child: %v\n%s", e, b)
	}
}

func stageDistinct(t *testing.T, s *Store, raw []byte, mark byte) release.Manifest {
	t.Helper()
	raw = bytes.Clone(raw)
	raw[0] = mark
	m := manifest(raw)
	if e := s.Stage(context.Background(), m, m.ImageSize, bytes.NewReader(raw)); e != nil {
		t.Fatal(e)
	}
	return m
}

func stageDistinctUnpruned(t *testing.T, s *Store, raw []byte, mark byte) release.Manifest {
	t.Helper()
	data := bytes.Clone(raw)
	data[0] = mark
	m := manifest(data)
	path, err := s.ImagePath(m.ImageSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.publishNewImage(context.Background(), m, path, bytes.NewReader(data), m.ImageSize); err != nil {
		t.Fatal(err)
	}
	return m
}

func confirmRelease(t *testing.T, s *Store, hash, bootID string) {
	t.Helper()
	if e := s.Activate(hash); e != nil {
		t.Fatal(e)
	}
	if _, e := s.BeginBoot(bootID); e != nil {
		t.Fatal(e)
	}
	if e := s.Confirm(bootID, hash); e != nil {
		t.Fatal(e)
	}
}

func writeSelectionTicket(t *testing.T, s *Store, selection Selection) {
	t.Helper()
	if err := WriteBootTicket(filepath.Join(s.root, "boot.json"), selection.BootID, selection.Manifest.ImageSHA256, selection.Trial, selection.FallbackImageSHA256); err != nil {
		t.Fatal(err)
	}
}

func confirmReleaseWithTicket(t *testing.T, s *Store, hash, bootID string) {
	t.Helper()
	if err := s.Activate(hash); err != nil {
		t.Fatal(err)
	}
	selection, err := s.BeginBoot(bootID)
	if err != nil {
		t.Fatal(err)
	}
	writeSelectionTicket(t, s, selection)
	if err := s.Confirm(bootID, hash); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionKeepsFactoryAlongsideCurrentAndPrevious(t *testing.T) {
	s, factory, raw := fixture(t)
	first := stageDistinct(t, s, raw, 21)
	confirmReleaseWithTicket(t, s, first.ImageSHA256, "retention-a")

	second := stageDistinct(t, s, raw, 22)
	confirmReleaseWithTicket(t, s, second.ImageSHA256, "retention-b")

	factoryImage, _ := releasePaths(t, s, factory.ImageSHA256)
	firstImage, _ := releasePaths(t, s, first.ImageSHA256)
	secondImage, _ := releasePaths(t, s, second.ImageSHA256)
	mustExist(t, factoryImage)
	mustExist(t, firstImage)
	mustExist(t, secondImage)
	status, err := s.Status()
	if err != nil || status.Good != second.ImageSHA256 || status.Previous != first.ImageSHA256 {
		t.Fatalf("current/fallback state = %+v %v", status, err)
	}

	if err := os.WriteFile(filepath.Join(s.root, "state.json"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback, err := s.LastFallbackSelection("retention-recovery")
	if err != nil || fallback.Manifest.ImageSHA256 != second.ImageSHA256 || fallback.FallbackImageSHA256 != first.ImageSHA256 {
		t.Fatalf("corrupt-state fallback = %+v %v", fallback, err)
	}
	if err := os.WriteFile(secondImage, []byte("damaged current"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback, err = s.LastFallbackSelection("retention-recovery")
	if err != nil || fallback.Manifest.ImageSHA256 != first.ImageSHA256 {
		t.Fatalf("damaged current did not recover to previous: %+v %v", fallback, err)
	}
	if err := s.RecordFallbackContext(context.Background(), "retention-recovery", first.ImageSHA256); err != nil {
		t.Fatalf("record stable ticket fallback: %v", err)
	}
}

func TestTrialTicketKeepsKnownGoodFallbackWhenStateIsCorrupt(t *testing.T) {
	s, factory, raw := fixture(t)
	first := stageDistinct(t, s, raw, 31)
	confirmReleaseWithTicket(t, s, first.ImageSHA256, "trial-fallback-a")
	second := stageDistinct(t, s, raw, 32)
	if err := s.Activate(second.ImageSHA256); err != nil {
		t.Fatal(err)
	}
	trial, err := s.BeginBoot("trial-fallback-b")
	if err != nil || !trial.Trial || trial.FallbackImageSHA256 != first.ImageSHA256 {
		t.Fatalf("trial selection = %+v %v", trial, err)
	}
	writeSelectionTicket(t, s, trial)
	if err := os.WriteFile(filepath.Join(s.root, "state.json"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	fallback, err := s.LastFallbackSelection("trial-recovery")
	if err != nil || fallback.Manifest.ImageSHA256 != first.ImageSHA256 {
		t.Fatalf("trial fallback = %+v %v", fallback, err)
	}
	if err := s.RecordFallbackContext(context.Background(), "trial-recovery", first.ImageSHA256); err != nil {
		t.Fatalf("record trial fallback: %v", err)
	}
	factoryImage, _ := releasePaths(t, s, factory.ImageSHA256)
	mustExist(t, factoryImage)
}

func TestLastFallbackSelectionIgnoresMalformedOptionalSidecar(t *testing.T) {
	s, _, raw := fixture(t)
	first := stageDistinct(t, s, raw, 41)
	confirmReleaseWithTicket(t, s, first.ImageSHA256, "sidecar-first")
	second := stageDistinct(t, s, raw, 42)
	confirmReleaseWithTicket(t, s, second.ImageSHA256, "sidecar-second")

	ticketBody, err := json.Marshal(bootTicket{
		BootID:              "sidecar-recovery",
		ImageSHA256:         second.ImageSHA256,
		FallbackImageSHA256: first.ImageSHA256,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, "boot.json"), append(ticketBody, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, BootFallbackFilename), []byte("{malformed sidecar"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.root, "state.json"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}

	fallback, err := s.LastFallbackSelection("sidecar-recovery")
	if err != nil || fallback.Manifest.ImageSHA256 != second.ImageSHA256 || fallback.FallbackImageSHA256 != first.ImageSHA256 {
		t.Fatalf("valid ticket was blocked by malformed optional sidecar: %+v %v", fallback, err)
	}
}

func TestLastFallbackSelectionRequiresBootIDAndExplicitTrial(t *testing.T) {
	s, _, raw := fixture(t)
	first := stageDistinct(t, s, raw, 43)
	confirmReleaseWithTicket(t, s, first.ImageSHA256, "ticket-first")
	second := stageDistinct(t, s, raw, 44)
	confirmReleaseWithTicket(t, s, second.ImageSHA256, "ticket-second")
	if err := os.WriteFile(filepath.Join(s.root, "state.json"), []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(s.root, BootFallbackFilename)); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}

	stableTicket := func(bootID, trial string) string {
		return fmt.Sprintf(`{"boot_id":%s,"image_sha256":%q,"fallback_image_sha256":%q,"trial":%s}`,
			bootID, second.ImageSHA256, first.ImageSHA256, trial)
	}
	malformed := []struct {
		name string
		body string
	}{
		{
			name: "missing boot_id",
			body: fmt.Sprintf(`{"image_sha256":%q,"fallback_image_sha256":%q,"trial":false}`, second.ImageSHA256, first.ImageSHA256),
		},
		{name: "null boot_id", body: stableTicket("null", "false")},
		{name: "wrong boot_id type", body: stableTicket("7", "false")},
		{name: "invalid boot_id value", body: stableTicket(`"bad id"`, "false")},
		{
			name: "missing trial",
			body: fmt.Sprintf(`{"boot_id":"ticket-recovery","image_sha256":%q,"fallback_image_sha256":%q}`, second.ImageSHA256, first.ImageSHA256),
		},
		{name: "null trial", body: stableTicket(`"ticket-recovery"`, "null")},
		{name: "string trial", body: stableTicket(`"ticket-recovery"`, `"false"`)},
		{name: "number trial", body: stableTicket(`"ticket-recovery"`, "0")},
	}
	for _, tc := range malformed {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := s.LastFallbackSelection("fallback-recovery"); !errors.Is(err, errUnreadableBootTicket) {
				t.Fatalf("LastFallbackSelection error = %v, want %v", err, errUnreadableBootTicket)
			}
		})
	}

	valid := []struct {
		name string
		body string
		want string
	}{
		{name: "stable", body: stableTicket(`"ticket-recovery"`, "false"), want: second.ImageSHA256},
		{name: "trial", body: stableTicket(`"ticket-recovery"`, "true"), want: first.ImageSHA256},
	}
	for _, tc := range valid {
		t.Run("valid "+tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			fallback, err := s.LastFallbackSelection("fallback-recovery")
			if err != nil || fallback.Manifest.ImageSHA256 != tc.want {
				t.Fatalf("LastFallbackSelection = %+v, %v; want image %s", fallback, err, tc.want)
			}
		})
	}
}

func setAge(t *testing.T, path string, age time.Duration) {
	t.Helper()
	when := time.Now().Add(age)
	if e := os.Chtimes(path, when, when); e != nil {
		t.Fatal(e)
	}
}

func mustExist(t *testing.T, path string) {
	t.Helper()
	if _, e := os.Lstat(path); e != nil {
		t.Fatal(path, e)
	}
}

func mustAbsent(t *testing.T, path string) {
	t.Helper()
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("%s still present: %v", path, e)
	}
}

func writeReleaseSplash(t *testing.T, s *Store, hash string) (string, string) {
	t.Helper()
	rbf, digest, e := SplashPaths(s.root, hash)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(filepath.Dir(rbf), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(rbf, []byte("splash-"+hash), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(digest, []byte(hash+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	return rbf, digest
}

func releasePaths(t *testing.T, s *Store, hash string) (string, string) {
	t.Helper()
	image, e := s.ImagePath(hash)
	if e != nil {
		t.Fatal(e)
	}
	return image, filepath.Join(s.root, "manifests", hash+".json")
}

func TestStagePrunesOldestUnreferencedImageOnly(t *testing.T) {
	s, factory, raw := fixture(t)
	previous := stageDistinctUnpruned(t, s, raw, 1)
	confirmRelease(t, s, previous.ImageSHA256, "boot-a")
	good := stageDistinctUnpruned(t, s, raw, 2)
	confirmRelease(t, s, good.ImageSHA256, "boot-b")
	looped := stageDistinctUnpruned(t, s, raw, 3)
	booted := stageDistinctUnpruned(t, s, raw, 4)
	staleOld := stageDistinctUnpruned(t, s, raw, 5)
	staleNew := stageDistinctUnpruned(t, s, raw, 6)
	factoryImage, factoryManifest := releasePaths(t, s, factory.ImageSHA256)
	previousImage, previousManifest := releasePaths(t, s, previous.ImageSHA256)
	goodImage, goodManifest := releasePaths(t, s, good.ImageSHA256)
	loopImage, loopManifest := releasePaths(t, s, looped.ImageSHA256)
	bootImage, bootManifest := releasePaths(t, s, booted.ImageSHA256)
	oldImage, oldManifest := releasePaths(t, s, staleOld.ImageSHA256)
	newImage, newManifest := releasePaths(t, s, staleNew.ImageSHA256)
	setAge(t, loopImage, -6*time.Hour)
	setAge(t, bootImage, -5*time.Hour)
	setAge(t, oldImage, -4*time.Hour)
	setAge(t, newImage, -time.Hour)
	ticket := fmt.Sprintf("{\"boot_id\":\"boot-kept\",\"image_sha256\":\"%s\",\"trial\":false}\n", booted.ImageSHA256)
	if e := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte(ticket), 0600); e != nil {
		t.Fatal(e)
	}
	bootloader := filepath.Join(s.root, "u-boot.txt")
	if e := os.WriteFile(bootloader, []byte("keep\n"), 0600); e != nil {
		t.Fatal(e)
	}
	note := filepath.Join(s.root, "images", "not-an-image.txt")
	if e := os.WriteFile(note, []byte("keep\n"), 0600); e != nil {
		t.Fatal(e)
	}
	oldSplash, oldDigest := writeReleaseSplash(t, s, staleOld.ImageSHA256)
	goodSplash, goodDigest := writeReleaseSplash(t, s, good.ImageSHA256)
	s.availableBytes = func(string) (uint64, error) {
		if _, e := os.Lstat(oldImage); e == nil {
			return 0, nil
		}
		return 1 << 30, nil
	}
	s.loopBackings = func() ([]string, error) { return []string{loopImage + " (deleted)"}, nil }
	spill := t.TempDir()
	s.spillRoot = spill
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); e != nil {
		t.Fatal(e)
	}
	mustAbsent(t, oldImage)
	mustAbsent(t, oldManifest)
	mustAbsent(t, oldSplash)
	mustAbsent(t, oldDigest)
	for _, path := range []string{factoryImage, factoryManifest, previousImage, previousManifest, goodImage, goodManifest, goodSplash, goodDigest, loopImage, loopManifest, bootImage, bootManifest, bootloader, note} {
		mustExist(t, path)
	}
	mustAbsent(t, newImage)
	mustAbsent(t, newManifest)
	if b, e := os.ReadFile(bootloader); e != nil || string(b) != "keep\n" {
		t.Fatalf("bootloader changed: %q %v", b, e)
	}
	kept, _ := releasePaths(t, s, staged.ImageSHA256)
	mustExist(t, kept)
	entries, e := os.ReadDir(spill)
	if e != nil || len(entries) != 0 {
		t.Fatalf("spill residue %v %v", entries, e)
	}
}

func TestStagePrunesSupersededImagesWhenSpaceRemains(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 8)
	image, manifestPath := releasePaths(t, s, stale.ImageSHA256)
	incoming := bytes.Clone(raw)
	incoming[0] = 9
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); e != nil {
		t.Fatal(e)
	}
	mustAbsent(t, image)
	mustAbsent(t, manifestPath)
}

func TestStageReportsInsufficientStorageWithoutDeletingRetainedImages(t *testing.T) {
	s, factory, raw := fixture(t)
	looped := stageDistinctUnpruned(t, s, raw, 3)
	booted := stageDistinctUnpruned(t, s, raw, 4)
	loopImage, loopManifest := releasePaths(t, s, looped.ImageSHA256)
	bootImage, bootManifest := releasePaths(t, s, booted.ImageSHA256)
	factoryImage, factoryManifest := releasePaths(t, s, factory.ImageSHA256)
	ticket := fmt.Sprintf("{\"boot_id\":\"boot-kept\",\"image_sha256\":\"%s\",\"trial\":true}\n", booted.ImageSHA256)
	if e := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte(ticket), 0600); e != nil {
		t.Fatal(e)
	}
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return []string{loopImage}, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); !errors.Is(e, ErrInsufficientStorage) {
		t.Fatalf("got %v", e)
	}
	for _, path := range []string{factoryImage, factoryManifest, loopImage, loopManifest, bootImage, bootManifest} {
		mustExist(t, path)
	}
}

func TestCapacityDoesNotMutateAndRespectsStageAdmission(t *testing.T) {
	s, factory, raw := fixture(t)
	stale := stageDistinctUnpruned(t, s, raw, 5)
	staleImage, staleManifest := releasePaths(t, s, stale.ImageSHA256)
	other := bytes.Clone(raw)
	other[0] = 7
	incoming := manifest(other)
	need := releaseStorageNeed(incoming.ImageSize)

	// A known existing image follows Stage's verification path even when the
	// release volume cannot hold a second copy.
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	got, err := s.CapacityContext(context.Background(), factory.ImageSHA256, factory.ImageSize)
	if err != nil || !got.Existing || !got.Possible {
		t.Fatalf("existing: %+v %v", got, err)
	}
	// Sufficient direct space does not depend on spill or a loop-device scan.
	s.availableBytes = func(string) (uint64, error) { return need, nil }
	s.loopBackings = func() ([]string, error) { return nil, errors.New("not needed") }
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || !got.Possible || got.Required != need {
		t.Fatalf("direct: %+v %v", got, err)
	}

	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	s.spillCandidates = func() []string { return nil }
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || got.Possible || got.Spill || got.Reclaimable == 0 {
		t.Fatalf("no spill: %+v %v", got, err)
	}
	// A directory outside the release root is not enough: Stage rejects a
	// spill on the same backing filesystem even if it has space.
	s.spillCandidates = func() []string { return []string{filepath.Dir(s.root)} }
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || got.Possible || got.Spill {
		t.Fatalf("same-device spill: %+v %v", got, err)
	}
	mustExist(t, staleImage)
	mustExist(t, staleManifest)

	// The fixture's explicit spill root matches Stage's test-only override.
	s.spillRoot = t.TempDir()
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || !got.Possible || !got.Spill || got.Reclaimable != uint64(len(raw)) {
		t.Fatalf("spill and reclaim: %+v %v", got, err)
	}
	// On the real FAT release filesystem a generous bound for the tiny
	// candidate is still below the splash reserve, so this is provably short.
	s.filesystemType = func(string) (uint32, error) { return uint32(unix.MSDOS_SUPER_MAGIC), nil }
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || got.Possible || !got.UpperKnown || got.ReclaimUpper >= got.Required {
		t.Fatalf("FAT short even after prune: %+v %v", got, err)
	}
	if err := os.MkdirAll(filepath.Join(s.root, "splashes"), 0700); err != nil {
		t.Fatal(err)
	}
	splash, _, err := SplashPaths(s.root, stale.ImageSHA256)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(splash, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(splash, 32<<20); err != nil {
		t.Fatal(err)
	}
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || !got.Possible || got.ReclaimUpper < 32<<20 {
		t.Fatalf("candidate splash must be counted: %+v %v", got, err)
	}
	mustExist(t, splash)
	if err := os.Remove(splash); err != nil {
		t.Fatal(err)
	}
	// A sparse image might reclaim much less than its logical length. It is
	// counted optimistically, so the capacity report never refuses because of
	// an underestimate; Stage checks actual free bytes after verified pruning.
	if err := os.Truncate(staleImage, 32<<20); err != nil {
		t.Fatal(err)
	}
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || !got.Possible || got.ReclaimUpper < 32<<20 {
		t.Fatalf("sparse optimistic bound: %+v %v", got, err)
	}
	// If filesystem type inspection fails, do not turn an uncertain estimate
	// into a no-space refusal.
	s.filesystemType = func(string) (uint32, error) { return 0, errors.New("unknown filesystem") }
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || !got.Possible || got.UpperKnown {
		t.Fatalf("unknown filesystem: %+v %v", got, err)
	}
	// A loop-backed image is protected and is not counted as reclaimable.
	s.loopBackings = func() ([]string, error) { return []string{staleImage}, nil }
	got, err = s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || got.Possible || got.Reclaimable != 0 {
		t.Fatalf("only protected images: %+v %v", got, err)
	}
	mustExist(t, staleImage)
	mustExist(t, staleManifest)
}

func TestCapacityFailClosedAndNeverTreatsEstimateAsGuaranteed(t *testing.T) {
	s, factory, raw := fixture(t)
	incomingBytes := bytes.Clone(raw)
	incomingBytes[0] = 10
	incoming := manifest(incomingBytes)
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.spillRoot = t.TempDir()
	s.loopBackings = func() ([]string, error) { return nil, errors.New("loop scan unavailable") }
	if _, err := s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize); err == nil {
		t.Fatal("capacity ignored the failed loop scan")
	}
	s.loopBackings = func() ([]string, error) { return nil, nil }
	if err := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize); err == nil {
		t.Fatal("capacity ignored the unreadable boot ticket")
	}
	if err := os.Remove(filepath.Join(s.root, "boot.json")); err != nil {
		t.Fatal(err)
	}

	// A hard link to the protected factory image would not actually free its
	// data; an estimate must not be used as proof that staging will fit.
	image, _ := releasePaths(t, s, factory.ImageSHA256)
	if err := os.Truncate(image, 32<<20); err != nil {
		t.Fatal(err)
	}
	linked := filepath.Join(s.root, "images", strings.Repeat("e", 64)+".img")
	if err := os.Link(image, linked); err != nil {
		t.Fatal(err)
	}
	s.filesystemType = func(string) (uint32, error) { return uint32(unix.MSDOS_SUPER_MAGIC), nil }
	got, err := s.CapacityContext(context.Background(), incoming.ImageSHA256, incoming.ImageSize)
	if err != nil || !got.Possible || got.Reclaimable == 0 {
		t.Fatalf("hard-link estimate: %+v %v", got, err)
	}
	mustExist(t, image)
	mustExist(t, linked)
}

func TestStageRefusesToPruneWhenBootTicketIsUnreadable(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	image, _ := releasePaths(t, s, stale.ImageSHA256)
	if e := os.WriteFile(filepath.Join(s.root, "boot.json"), []byte("nope"), 0600); e != nil {
		t.Fatal(e)
	}
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); !errors.Is(e, errUnreadableBootTicket) {
		t.Fatalf("got %v", e)
	}
	mustExist(t, image)
}

func TestStageRefusesToPruneWhenStateIsCorrupt(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	image, _ := releasePaths(t, s, stale.ImageSHA256)
	if e := os.WriteFile(filepath.Join(s.root, "state.json"), []byte("not-json"), 0600); e != nil {
		t.Fatal(e)
	}
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); !errors.Is(e, ErrCorruptState) {
		t.Fatalf("got %v", e)
	}
	mustExist(t, image)
}

func TestStageRefusesToPruneWhenLoopScanFails(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	image, _ := releasePaths(t, s, stale.ImageSHA256)
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, errors.New("sysfs unavailable") }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming))
	if e == nil || !strings.Contains(e.Error(), "refusing to prune releases") || !strings.Contains(e.Error(), "sysfs unavailable") {
		t.Fatalf("got %v", e)
	}
	mustExist(t, image)
}

func TestStageSkipsUnreferencedImageSymlink(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	staleImage, staleManifest := releasePaths(t, s, stale.ImageSHA256)
	outside := filepath.Join(t.TempDir(), "u-boot.txt")
	if e := os.WriteFile(outside, []byte("bootloader\n"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(s.root, "images", strings.Repeat("e", 64)+".img")
	if e := os.Symlink(outside, link); e != nil {
		t.Fatal(e)
	}
	setAge(t, link, -8*time.Hour)
	setAge(t, staleImage, -time.Hour)
	s.availableBytes = func(string) (uint64, error) {
		if _, e := os.Lstat(staleImage); e == nil {
			return 0, nil
		}
		return 1 << 30, nil
	}
	s.loopBackings = func() ([]string, error) { return nil, nil }
	s.spillRoot = t.TempDir()
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); e != nil {
		t.Fatal(e)
	}
	mustAbsent(t, staleImage)
	mustAbsent(t, staleManifest)
	mustExist(t, link)
	if b, e := os.ReadFile(outside); e != nil || string(b) != "bootloader\n" {
		t.Fatalf("symlink target changed: %q %v", b, e)
	}
}

func TestStageLowSpaceFailedUploadKeepsUnreferencedRelease(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	image, manifestPath := releasePaths(t, s, stale.ImageSHA256)
	spill := t.TempDir()
	s.spillRoot = spill
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	t.Run("truncated", func(t *testing.T) {
		e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming[:len(incoming)/2]))
		if e == nil || !strings.Contains(e.Error(), "upload size mismatch") {
			t.Fatalf("got %v", e)
		}
		mustExist(t, image)
		mustExist(t, manifestPath)
		assertSpillEmpty(t, spill)
	})
	t.Run("corrupt", func(t *testing.T) {
		bad := bytes.Clone(incoming)
		bad[0] ^= 0xff
		e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(bad))
		if e == nil || !strings.Contains(e.Error(), "SHA-256") {
			t.Fatalf("got %v", e)
		}
		mustExist(t, image)
		mustExist(t, manifestPath)
		assertSpillEmpty(t, spill)
	})
}

func TestStageDropsAbandonedSpillFileBeforePrune(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	staleImage, _ := releasePaths(t, s, stale.ImageSHA256)
	spill := t.TempDir()
	abandoned := filepath.Join(spill, ".stage-spill-abandoned")
	if e := os.WriteFile(abandoned, bytes.Repeat([]byte("x"), 64), 0600); e != nil {
		t.Fatal(e)
	}
	keep := filepath.Join(spill, "keep.txt")
	if e := os.WriteFile(keep, []byte("keep\n"), 0600); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(spill, ".stage-spill-link")
	if e := os.Symlink(keep, link); e != nil {
		t.Fatal(e)
	}
	nested := filepath.Join(spill, ".stage-spill-dir")
	if e := os.Mkdir(nested, 0700); e != nil {
		t.Fatal(e)
	}
	s.spillRoot = spill
	s.availableBytes = func(string) (uint64, error) {
		if _, e := os.Lstat(staleImage); e == nil {
			return 0, nil
		}
		return 1 << 30, nil
	}
	s.loopBackings = func() ([]string, error) { return nil, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); e != nil {
		t.Fatal(e)
	}
	mustAbsent(t, abandoned)
	mustAbsent(t, staleImage)
	mustExist(t, keep)
	mustExist(t, link)
	mustExist(t, nested)
	if b, e := os.ReadFile(keep); e != nil || string(b) != "keep\n" {
		t.Fatalf("spill neighbor changed: %q %v", b, e)
	}
	published, _ := releasePaths(t, s, staged.ImageSHA256)
	mustExist(t, published)
	entries, e := os.ReadDir(spill)
	if e != nil {
		t.Fatal(e)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".stage-spill-") && entry.Type().IsRegular() {
			t.Fatalf("abandoned spill file remains: %s", entry.Name())
		}
	}
}

func TestStageLowSpaceWithoutSpillDoesNotPrune(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	image, manifestPath := releasePaths(t, s, stale.ImageSHA256)
	s.spillCandidates = func() []string { return nil }
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); !errors.Is(e, ErrInsufficientStorage) {
		t.Fatalf("got %v", e)
	}
	mustExist(t, image)
	mustExist(t, manifestPath)
	published, _ := releasePaths(t, s, staged.ImageSHA256)
	mustAbsent(t, published)
}

func TestStageKeepsRoomForTheConfirmationSplash(t *testing.T) {
	s, _, raw := fixture(t)
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	s.spillCandidates = func() []string { return nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	short := uint64(staged.ImageSize) + releaseHeadroom
	if short >= releaseStorageNeed(staged.ImageSize) || SplashReserve != MaxStagedSplash+MaxSplashSidecar+MaxStagedSplash {
		t.Fatal("splash reserve is not the temporary copy beyond the 1 MiB margin")
	}
	s.availableBytes = func(string) (uint64, error) { return short, nil }
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); !errors.Is(e, ErrInsufficientStorage) {
		t.Fatalf("image plus 1 MiB margin accepted without splash reserve: %v", e)
	}
	published, _ := releasePaths(t, s, staged.ImageSHA256)
	mustAbsent(t, published)
	s.availableBytes = func(string) (uint64, error) { return releaseStorageNeed(staged.ImageSize), nil }
	if e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming)); e != nil {
		t.Fatal(e)
	}
	mustExist(t, published)
}

func TestStageRejectsSpillInsideReleaseRoot(t *testing.T) {
	s, _, raw := fixture(t)
	stale := stageDistinct(t, s, raw, 5)
	image, _ := releasePaths(t, s, stale.ImageSHA256)
	s.spillRoot = filepath.Join(s.root, "images")
	s.availableBytes = func(string) (uint64, error) { return 0, nil }
	s.loopBackings = func() ([]string, error) { return nil, nil }
	incoming := bytes.Clone(raw)
	incoming[0] = 7
	staged := manifest(incoming)
	e := s.Stage(context.Background(), staged, staged.ImageSize, bytes.NewReader(incoming))
	if e == nil || !strings.Contains(e.Error(), "inside the release root") {
		t.Fatalf("got %v", e)
	}
	mustExist(t, image)
}

func TestAdmissionFilesystemRejectsMemorySameDeviceAndShortVolumes(t *testing.T) {
	need := uint64(releaseHeadroom + 10)
	base := unix.Statfs_t{Type: unix.EXT4_SUPER_MAGIC, Bsize: 4096, Bavail: 1 << 20}
	if !admissionFilesystem(base, 2, 1, need) {
		t.Fatal("ext4 spill rejected")
	}
	if admissionFilesystem(base, 1, 1, need) {
		t.Fatal("same device accepted")
	}
	if admissionFilesystem(base, 0, 1, need) {
		t.Fatal("missing device accepted")
	}
	memory := base
	memory.Type = unix.TMPFS_MAGIC
	if admissionFilesystem(memory, 2, 1, need) {
		t.Fatal("tmpfs accepted")
	}
	if !memoryFilesystem(uint32(unix.RAMFS_MAGIC)) {
		t.Fatal("ramfs accepted")
	}
	readonly := base
	readonly.Flags = unix.ST_RDONLY
	if admissionFilesystem(readonly, 2, 1, need) {
		t.Fatal("read-only filesystem accepted")
	}
	short := base
	short.Bavail = 0
	if admissionFilesystem(short, 2, 1, need) {
		t.Fatal("short filesystem accepted")
	}
}

func TestSpillUsableRejectsReleaseVolume(t *testing.T) {
	s, _, _ := fixture(t)
	if s.spillUsable(s.root, 4096) {
		t.Fatal("release root usable as spill")
	}
	if s.spillUsable(filepath.Join(s.root, "images"), 4096) {
		t.Fatal("release image directory usable as spill")
	}
	if s.spillUsable(t.TempDir(), 4096) {
		t.Fatal("same-device directory usable as spill")
	}
}

func TestLoopBackingSkipsEmptyOptical(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"sda", "sdb", "mmcblk0", "loop0"} {
		if e := os.MkdirAll(filepath.Join(root, name, "device"), 0o700); e != nil {
			t.Fatal(e)
		}
	}
	write := func(name, size, removable, scsi string) {
		t.Helper()
		base := filepath.Join(root, name)
		if e := os.WriteFile(filepath.Join(base, "size"), []byte(size+"\n"), 0o600); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(filepath.Join(base, "removable"), []byte(removable+"\n"), 0o600); e != nil {
			t.Fatal(e)
		}
		if scsi != "" {
			if e := os.WriteFile(filepath.Join(base, "device", "type"), []byte(scsi+"\n"), 0o600); e != nil {
				t.Fatal(e)
			}
		}
	}
	write("sda", "0", "1", "5")
	write("sdb", "15633408", "1", "0")
	write("mmcblk0", "62333952", "1", "")
	write("loop0", "2048", "0", "")
	if e := syscall.Mkfifo(filepath.Join(root, "sda", "loop", "backing_file"), 0o600); e != nil {
		// loop/ does not exist yet.
		if e = os.MkdirAll(filepath.Join(root, "sda", "loop"), 0o700); e != nil {
			t.Fatal(e)
		}
		if e = syscall.Mkfifo(filepath.Join(root, "sda", "loop", "backing_file"), 0o600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.MkdirAll(filepath.Join(root, "loop0", "loop"), 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "loop0", "loop", "backing_file"), []byte("/media/fat/fogcast/releases/images/abc.img\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	// FESDATA partition is not a loop and must not be opened.
	if e := os.MkdirAll(filepath.Join(root, "mmcblk0", "mmcblk0p3"), 0o700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "mmcblk0", "mmcblk0p3", "size"), []byte("41943040\n"), 0o600); e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	var paths []string
	var err error
	go func() {
		defer close(done)
		paths, err = loopBackingFilesFrom(root)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("loop scan blocked on the empty optical device")
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "/media/fat/fogcast/releases/images/abc.img" {
		t.Fatalf("backing = %v", paths)
	}
}

func assertSpillEmpty(t *testing.T, spill string) {
	t.Helper()
	entries, e := os.ReadDir(spill)
	if e != nil || len(entries) != 0 {
		t.Fatalf("spill residue %v %v", entries, e)
	}
}
