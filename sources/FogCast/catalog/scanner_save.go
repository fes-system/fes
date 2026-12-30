package catalog

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// A large folder on a network share takes minutes to read. Its games are
// saved while it is read: the first ones soon, later ones less often, because
// each save makes the open screens read their lists again.
const (
	scanSaveFirst   = time.Second
	scanSaveLongest = 15 * time.Second
	// scanKeepTimeout bounds the last save of a scan that was stopped.
	scanKeepTimeout = 2 * time.Second
)

// scanSaver saves the games of a root whose scan is still under way. It only
// adds and updates games. What the root no longer has is known once the whole
// root is read, so ScanSession.Complete marks the missing ones.
type scanSaver struct {
	scanner  Scanner
	root     Root
	previous map[string]sourceIndex
	clock    func() time.Time

	due      time.Time
	interval time.Duration
	done     int // candidates looked at
	games    int // of those, the playable ones
	changes  map[string]Change
}

// newScanSaver returns nil, which saves nothing, for a system whose games are
// only known once every file is read: arcade games listed twice and Model 3
// clones are sorted out at the end.
func (s Scanner) newScanSaver(root Root, previous map[string]sourceIndex) *scanSaver {
	if root.System == protocol.ArcadePlatform || root.System == protocol.Model3Platform {
		return nil
	}
	clock := s.now
	if clock == nil {
		clock = time.Now
	}
	return &scanSaver{
		scanner: s, root: root, previous: previous, clock: clock,
		due: clock().Add(scanSaveFirst), interval: scanSaveFirst, changes: make(map[string]Change),
	}
}

// save writes the new and changed games among candidates when a save is due.
func (v *scanSaver) save(ctx context.Context, candidates []Candidate, checked, unrecognised int) error {
	if v == nil || v.clock().Before(v.due) {
		return nil
	}
	saved, err := v.write(ctx, candidates)
	if err != nil {
		return err
	}
	if saved {
		v.interval = min(2*v.interval, scanSaveLongest)
	}
	v.due = v.clock().Add(v.interval)
	if v.scanner.OnProgress != nil {
		v.scanner.OnProgress(ScanProgress{
			RootID: v.root.ID, System: v.root.System, State: "scanning",
			Checked: checked, Unrecognised: unrecognised, Games: v.games, Saved: saved,
		})
	}
	return nil
}

// keep saves what a scan that did not finish has read, so the next one does
// not open those files again.
func (v *scanSaver) keep(ctx context.Context, candidates []Candidate) error {
	if v == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), scanKeepTimeout)
	defer cancel()
	saved, err := v.write(ctx, candidates)
	if saved && v.scanner.OnProgress != nil {
		v.scanner.OnProgress(ScanProgress{
			RootID: v.root.ID, System: v.root.System, State: "waiting", Checked: v.done, Games: v.games, Saved: true,
		})
	}
	return err
}

func (v *scanSaver) write(ctx context.Context, candidates []Candidate) (bool, error) {
	var changed []Candidate
	games := v.games
	for _, candidate := range candidates[v.done:] {
		if candidate.State == SourceStateAvailable {
			games++
		}
		if !readFailed(candidate.Reason) && !v.known(candidate) {
			changed = append(changed, candidate)
		}
	}
	// A save that fails leaves these for the next one, or for keep.
	saved := func() { v.done, v.games = len(candidates), games }
	if len(changed) == 0 {
		saved()
		return false, nil
	}
	if v.scanner.admit != nil {
		release, err := v.scanner.admit(ctx)
		if err != nil {
			return false, err
		}
		defer release()
	}
	session, err := v.scanner.beginRootScanAfterContention(ctx, v.root)
	if err != nil {
		return false, err
	}
	defer session.Rollback()
	changes := make([]Change, len(changed))
	for i, candidate := range changed {
		if changes[i], err = session.Observe(ctx, candidate); err != nil {
			return false, err
		}
	}
	if err := session.Pause(ctx); err != nil {
		return false, err
	}
	for i, candidate := range changed {
		v.changes[candidate.ID] = changes[i]
	}
	saved()
	return true, nil
}

// known reports whether the library already holds candidate as it is now.
func (v *scanSaver) known(candidate Candidate) bool {
	previous, ok := v.previous[candidate.RelativePath]
	return ok && previous.Kind == candidate.Kind && previous.State == candidate.State &&
		previous.Reason == candidate.Reason && previous.Fingerprint == candidate.Fingerprint
}

// count gives the finished scan's report the changes of the saves before it,
// which its last pass saw as unchanged games.
func (v *scanSaver) count(report *RootReport) {
	if v == nil {
		return
	}
	for _, change := range v.changes {
		switch change {
		case ChangeAdded:
			report.Added++
		case ChangeUpdated:
			report.Updated++
		default:
			continue
		}
		report.Unchanged--
	}
}

// readFailed reports whether reason says that a file could not be read, which
// says nothing about the file itself.
func readFailed(reason string) bool {
	return reason == reasonSourceUnreadable || reason == reasonSourceDisappeared
}

// zipFailureReason tells a damaged zip from one that could not be read.
func zipFailureReason(err error) string {
	if errors.Is(err, zip.ErrFormat) || errors.Is(err, zip.ErrAlgorithm) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return reasonZIPCorrupt
	}
	return reasonSourceUnreadable
}
