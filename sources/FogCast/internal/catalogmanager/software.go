package catalogmanager

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/appliance/softwarecontrol"
	"github.com/fes-system/fes/sources/software/corecatalog"
)

// JobSoftware installs a kit software release from the catalog and queues it.
const JobSoftware JobKind = "software"

// Requesters recorded in the supervisor's receipts for catalog activations.
const (
	SoftwareRequesterManual    = "catalog-updater"
	SoftwareRequesterAutomatic = "catalog-updater-auto"
)

// SoftwareKit is the kit's software supervisor, reached through the host.
type SoftwareKit interface {
	KitSoftwareStatus(context.Context) (softwarecontrol.Status, error)
	KitSoftwareReleases(context.Context) ([]software.Release, error)
	InstallKitSoftware(context.Context, int64, io.Reader, string) (software.Release, error)
	QueueKitSoftware(context.Context, string, string) (softwarecontrol.Status, error)
}

// SoftwareState is where the kit stands against its channel's kit software.
type SoftwareState string

const (
	// SoftwareNone: the channel publishes no kit software for this board.
	SoftwareNone SoftwareState = "none"
	// SoftwareCurrent: the kit already runs the channel's newest release.
	SoftwareCurrent SoftwareState = "current"
	// SoftwareAvailable: the channel's newest release differs from the running one.
	SoftwareAvailable SoftwareState = "available"
	// SoftwarePending: the supervisor holds a queued or running activation.
	SoftwarePending SoftwareState = "pending"
)

// SoftwareOffer is the newest official kit software for the kit's board and
// whether the updater may install it without being asked.
type SoftwareOffer struct {
	State    SoftwareState
	SourceID string
	Entry    corecatalog.SoftwareV2
	// Board is the running release's manifest board, the value kit_software
	// entries carry as platform. BaseContract and Architecture are the
	// running release's, which the base image accepts exactly. The running
	// release is the active bundle: after an image change the supervisor
	// runs the new image's factory release while it holds back a selection
	// built for the old base.
	Board          string
	BaseContract   string
	Architecture   string
	RunningID      string
	RunningVersion string
	PendingID      string
	// Committed is when the source of a running factory release was committed,
	// or zero for any other release and for one that does not record it.
	Committed time.Time
	// Automatic is true when installing Entry only moves the kit forward
	// along its channel: the kit runs its base image's factory release and
	// Entry is newer than it, or it runs an older release of the same channel. A release the kit already tried
	// and recovered from, or that was cancelled, is never automatic.
	Automatic bool
	Reason    string
	// Outcome is how an earlier switch to Entry ended when it did not stay:
	// recovered, cancelled or empty.
	Outcome string
}

const factoryVersionPrefix = "factory-"

// factoryCommitted is when a factory release's source was committed. ok is
// false for another release, or for one that does not record the time.
func factoryCommitted(m software.Manifest) (time.Time, bool) {
	if !strings.HasPrefix(m.Version, factoryVersionPrefix) {
		return time.Time{}, false
	}
	return m.Committed()
}

// publishedBefore reports whether an entry was published no later than t.
// Nothing is published before its source is committed, so an entry published
// before a factory release was committed holds older source than it.
func publishedBefore(publishedAt string, t time.Time) bool {
	published, err := time.Parse(time.RFC3339, publishedAt)
	return err == nil && !published.After(t)
}

// PlanKitSoftware compares the kit's selection with the official sources'
// kit_software entries. Only official sources are considered: the supervisor
// checks that a bundle fits the base image, not who published it. An entry
// for another base contract, or one in unusable (a bundle already found to
// be built for another base), is passed over for the next newest.
func PlanKitSoftware(sources []SourceState, status softwarecontrol.Status, releases []software.Release, unusable map[string]bool) (SoftwareOffer, error) {
	running := status.ActiveBundle
	if !software.ValidID(running) {
		running = status.Selected
	}
	offer := SoftwareOffer{State: SoftwareNone, RunningID: running}
	for _, release := range releases {
		if release.ID == running {
			offer.Board = release.Manifest.Board
			offer.BaseContract = release.Manifest.BaseContract
			offer.Architecture = release.Manifest.Architecture
			offer.RunningVersion = release.Manifest.Version
			offer.Committed, _ = factoryCommitted(release.Manifest)
		}
	}
	if offer.Board == "" {
		return offer, errors.New("running kit software is not in the kit's release inventory")
	}
	if status.Pending != nil {
		offer.PendingID = status.Pending.Candidate
	}

	// entries holds every official entry for this board; the offer is the
	// newest one this base can take.
	var entries []corecatalog.SoftwareV2
	var sourceIDs []string
	for _, st := range sources {
		if !st.Source.Enabled || !st.Source.Official || st.Index == nil {
			continue
		}
		for _, sw := range st.Index.KitSoftware {
			if sw.Platform == offer.Board && software.ValidID(sw.ID) {
				entries = append(entries, sw)
				sourceIDs = append(sourceIDs, st.Source.ID)
			}
		}
	}
	newest := -1
	for i, sw := range entries {
		if unusable[sw.ID] || (sw.BaseContract != "" && sw.BaseContract != offer.BaseContract) {
			continue
		}
		if newest < 0 || softwareNewer(sw, entries[newest]) {
			newest = i
		}
	}
	if newest < 0 {
		offer.Reason = "no FES software published for this base image"
		return offer, nil
	}
	offer.Entry, offer.SourceID = entries[newest], sourceIDs[newest]

	switch {
	case offer.PendingID != "":
		offer.State = SoftwarePending
		offer.Reason = "switch pending until your FES is idle"
		return offer, nil
	case offer.Entry.ID == running:
		offer.State = SoftwareCurrent
		return offer, nil
	case !offer.Committed.IsZero() && publishedBefore(offer.Entry.PublishedAt, offer.Committed):
		offer.State = SoftwareCurrent
		offer.Reason = "the FES software on the card is newer than this channel's"
		return offer, nil
	}
	offer.State = SoftwareAvailable
	for _, receipt := range status.Receipts {
		if receipt.Candidate != offer.Entry.ID {
			continue
		}
		switch receipt.Result {
		case "recovered":
			offer.Outcome = receipt.Result
			offer.Reason = "this release failed its start check before; install it from Settings to retry"
			return offer, nil
		case "cancelled":
			offer.Outcome = receipt.Result
			offer.Reason = "a switch to this release was cancelled"
			return offer, nil
		}
	}
	if strings.HasPrefix(offer.RunningVersion, factoryVersionPrefix) {
		if offer.Committed.IsZero() {
			offer.Reason = "the age of the FES software on the card is unknown"
			return offer, nil
		}
		offer.Automatic = true
		return offer, nil
	}
	for _, sw := range entries {
		if sw.ID == running && softwareNewer(offer.Entry, sw) {
			offer.Automatic = true
			return offer, nil
		}
	}
	offer.Reason = "the running FES software is not an older release of this channel"
	return offer, nil
}

// softwareNewer orders entries by published_at, then by ID so the choice is
// deterministic. The index validator guarantees RFC 3339 times.
func softwareNewer(a, b corecatalog.SoftwareV2) bool {
	ta, errA := time.Parse(time.RFC3339, a.PublishedAt)
	tb, errB := time.Parse(time.RFC3339, b.PublishedAt)
	if errA == nil && errB == nil && !ta.Equal(tb) {
		return ta.After(tb)
	}
	return a.ID > b.ID
}

// KitSoftwareOffer plans against the sources as last loaded.
func (m *Manager) KitSoftwareOffer(ctx context.Context) (SoftwareOffer, error) {
	if m.software == nil {
		return SoftwareOffer{}, errors.New("catalog manager: kit software is not managed here")
	}
	status, err := m.software.KitSoftwareStatus(ctx)
	if err != nil {
		return SoftwareOffer{}, fmt.Errorf("read kit software status: %w", err)
	}
	releases, err := m.software.KitSoftwareReleases(ctx)
	if err != nil {
		return SoftwareOffer{}, fmt.Errorf("read kit software releases: %w", err)
	}
	m.mu.RLock()
	unusable := make(map[string]bool, len(m.softwareUnusable))
	for id := range m.softwareUnusable {
		unusable[id] = true
	}
	m.mu.RUnlock()
	return PlanKitSoftware(m.Sources(), status, releases, unusable)
}

// markSoftwareUnusable passes over an entry whose bundle was built for
// another base image until the manager restarts.
func (m *Manager) markSoftwareUnusable(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.softwareUnusable == nil {
		m.softwareUnusable = make(map[string]bool)
	}
	m.softwareUnusable[id] = true
}

// EnqueueKitSoftware downloads offer's entry, checks it against the signed
// index, installs it and queues the switch. The supervisor switches at the
// next idle boundary and rolls back a release that fails its start check.
func (m *Manager) EnqueueKitSoftware(offer SoftwareOffer, requester string) (JobSnapshot, error) {
	if m.software == nil {
		return JobSnapshot{}, errors.New("catalog manager: kit software is not managed here")
	}
	if offer.State != SoftwareAvailable {
		return JobSnapshot{}, fmt.Errorf("catalog manager: no kit software update to install (%s)", offer.State)
	}
	entry := offer.Entry
	src, ok := m.sourceByID(offer.SourceID)
	if !ok || !src.Official {
		return JobSnapshot{}, fmt.Errorf("catalog manager: kit software source %q is not an official source", offer.SourceID)
	}
	return m.startJob(JobSoftware, offer.SourceID, entry.ID, "FES software "+entry.Version, func(ctx context.Context, id string) error {
		tmpDir, releaseStage, err := m.acquireStagingDir(JobSoftware, offer.SourceID, entry.ID, entry.SHA256)
		if err != nil {
			return err
		}
		defer releaseStage()
		defer os.RemoveAll(tmpDir)

		bundlePath := filepath.Join(tmpDir, "kit-software.tar")
		err = m.remote.DownloadBlob(ctx, src.ResolvedBaseURL(), entry.URL, entry.SHA256, entry.Size, bundlePath, func(d, tot int64) {
			m.updateJobProgress(id, PhaseDownloading, d, tot)
		})
		if err != nil {
			return err
		}
		m.updateJobProgress(id, PhaseVerifying, entry.Size, entry.Size)
		file, err := os.Open(bundlePath)
		if err != nil {
			return err
		}
		defer file.Close()
		release, err := software.InspectBundle(file)
		if err != nil {
			return fmt.Errorf("inspect kit software bundle: %w", err)
		}
		if release.ID != entry.ID || release.Manifest.Board != entry.Platform ||
			(entry.BaseContract != "" && release.Manifest.BaseContract != entry.BaseContract) {
			return fmt.Errorf("kit software bundle %s for %s does not match catalog entry %s for %s", release.ID, release.Manifest.Board, entry.ID, entry.Platform)
		}
		if release.Manifest.BaseContract != offer.BaseContract || release.Manifest.Architecture != offer.Architecture {
			m.markSoftwareUnusable(entry.ID)
			return fmt.Errorf("kit software %s is built for another base image", entry.Version)
		}
		if requester == SoftwareRequesterAutomatic && !offer.Committed.IsZero() {
			// A release can be published late, so its publication time alone
			// does not prove it newer. One that does not record its commit
			// time predates every factory release that does.
			if committed, ok := release.Manifest.Committed(); !ok || !committed.After(offer.Committed) {
				return fmt.Errorf("FES software %s is not newer than the one on the card", entry.Version)
			}
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		m.updateJobProgress(id, PhaseInstalling, entry.Size, entry.Size)
		if _, err := m.software.InstallKitSoftware(ctx, entry.Size, file, entry.ID); err != nil {
			return fmt.Errorf("install kit software: %w", err)
		}
		m.setJobPackageID(id, entry.ID)
		if _, err := m.software.QueueKitSoftware(ctx, entry.ID, requester); err != nil {
			return fmt.Errorf("queue kit software: %w", err)
		}
		return nil
	})
}

// SoftwareUpdater is the launcher's view of kit software in the catalog.
type SoftwareUpdater struct {
	Manager *Manager
}

// Offer plans against the official sources, reloading them first when
// refresh is set.
func (u SoftwareUpdater) Offer(ctx context.Context, refresh bool) (SoftwareOffer, error) {
	if u.Manager == nil {
		return SoftwareOffer{}, errors.New("catalog manager unavailable")
	}
	if refresh {
		u.Manager.RefreshSources(ctx)
	}
	return u.Manager.KitSoftwareOffer(ctx)
}

// Install starts the job for the current offer. An automatic install only
// proceeds when the offer is automatic; a person's install does not need that.
func (u SoftwareUpdater) Install(ctx context.Context, automatic bool) (JobSnapshot, error) {
	offer, err := u.Offer(ctx, false)
	if err != nil {
		return JobSnapshot{}, err
	}
	requester := SoftwareRequesterManual
	if automatic {
		if !offer.Automatic {
			return JobSnapshot{}, fmt.Errorf("catalog manager: kit software %s is not an automatic update: %s", offer.Entry.Version, offer.Reason)
		}
		requester = SoftwareRequesterAutomatic
	}
	return u.Manager.EnqueueKitSoftware(offer, requester)
}
