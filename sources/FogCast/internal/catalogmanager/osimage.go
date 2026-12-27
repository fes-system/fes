package catalogmanager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/appliance/software"
	"github.com/fes-system/fes/sources/software/corecatalog"
)

// JobOSImage downloads a Linux OS image from the catalog and stages it on the
// kit (ADR 0012). Staging does not change what boots.
const JobOSImage JobKind = "os-image"

// OSImageKit is the kit's appliance release store, reached through the host.
type OSImageKit interface {
	KitImageState(context.Context) (appliance.ImageState, error)
	StageKitImage(context.Context, []byte, int64, io.Reader) (appliance.ImageState, error)
	ActivateKitImage(context.Context, string) error
	ConfirmKitImage(context.Context) (appliance.BootStatus, error)
}

// OSImageState is where the kit stands against its channel's OS image.
type OSImageState string

const (
	// OSImageNone: the channel lists no image this kit can run.
	OSImageNone OSImageState = "none"
	// OSImageCurrent: the kit boots the channel's newest image.
	OSImageCurrent OSImageState = "current"
	// OSImageAvailable: a newer image can be downloaded and staged.
	OSImageAvailable OSImageState = "available"
	// OSImageStaged: the image is in the kit's release store, waiting to be
	// applied (a reboot into a trial of it).
	OSImageStaged OSImageState = "staged"
	// OSImageTrial: this boot is a trial of a new image that is not yet
	// confirmed.
	OSImageTrial OSImageState = "trial"
	// OSImageSoftwareFirst: the image needs kit software the kit does not run
	// yet. The kit software updater installs it first.
	OSImageSoftwareFirst OSImageState = "software-first"
	// OSImageFailed: the kit tried this image and fell back from it.
	OSImageFailed OSImageState = "failed"
)

// OSImageOffer is the newest official image for the kit and what to do next.
type OSImageOffer struct {
	State      OSImageState
	SourceID   string
	Entry      corecatalog.OSImageV2
	Descriptor corecatalog.OSImageDescriptor
	Platform   string
	// Running is the booted image and RunningVersion its release version.
	Running        string
	RunningVersion string
	// Automatic is true when the kit may download, stage and (once idle)
	// apply Entry without being asked: it boots its card's factory image and
	// Entry is newer than it, or it boots an older image of the same channel,
	// and has not fallen back from Entry.
	Automatic bool
	Reason    string
}

// Image is the offered image's SHA-256.
func (o OSImageOffer) Image() string { return o.Descriptor.Payload.SHA256 }

// osImageCandidate is an index entry and its descriptor.
type osImageCandidate struct {
	sourceID   string
	entry      corecatalog.OSImageV2
	descriptor corecatalog.OSImageDescriptor
}

// PlanOSImage compares the kit's release store with the channel. candidates
// are the official entries for the kit's platform whose descriptors loaded,
// newest first. tried holds the images this kit activated from the catalog;
// one that is neither booted nor pending is an image the kit fell back from.
// selected is the kit software release the supervisor runs, or nil.
// committed is when the source of the booted image's factory software was
// committed, the image's own age, or zero when the kit does not know it.
func PlanOSImage(state appliance.ImageState, platform string, candidates []osImageCandidate, tried map[string]bool, selected *software.Release, committed time.Time) OSImageOffer {
	status := state.Status
	offer := OSImageOffer{State: OSImageNone, Platform: platform, Running: status.ImageSHA256}
	factory := false
	stored := make(map[string]bool, len(state.Images))
	for _, img := range state.Images {
		stored[img.ImageSHA256] = true
		if img.ImageSHA256 == status.ImageSHA256 {
			offer.RunningVersion = img.Version
			for _, reason := range img.ProtectionReasons {
				if reason == "factory" {
					factory = true
				}
			}
		}
	}
	if status.Trial {
		offer.State = OSImageTrial
		offer.Reason = "this boot is a trial of a new image"
		return offer
	}
	if len(candidates) == 0 {
		offer.Reason = "no OS image published for this FES"
		return offer
	}
	newest := candidates[0]
	offer.SourceID, offer.Entry, offer.Descriptor = newest.sourceID, newest.entry, newest.descriptor
	image := newest.descriptor.Payload.SHA256
	switch {
	case image == status.ImageSHA256:
		offer.State = OSImageCurrent
		return offer
	case factory && !committed.IsZero() && publishedBefore(newest.entry.PublishedAt, committed):
		offer.State = OSImageCurrent
		offer.Reason = "the image on the card is newer than this channel's"
		return offer
	case tried[image] && status.Pending != image && !stored[image]:
		offer.State = OSImageFailed
		offer.Reason = "your FES tried this image and went back to the one it had; download it from Settings to retry"
		return offer
	case tried[image] && status.Pending != image:
		// Staged again after a fallback: Settings may restart into it, the
		// idle rule does not.
		offer.State = OSImageStaged
		offer.Reason = "your FES went back from this image once; restart into it from Settings to retry"
		return offer
	}
	if selected != nil {
		if reason := softwareBlocksImage(newest.descriptor, *selected); reason != "" {
			offer.State = OSImageSoftwareFirst
			offer.Reason = reason
			return offer
		}
	}
	offer.State = OSImageAvailable
	if stored[image] || status.Pending == image {
		offer.State = OSImageStaged
	}
	if factory {
		if committed.IsZero() {
			offer.Reason = "the age of the image on the card is unknown"
			return offer
		}
		offer.Automatic = true
		return offer
	}
	for _, c := range candidates[1:] {
		if c.entry.Version == offer.RunningVersion && c.descriptor.Payload.SHA256 == status.ImageSHA256 {
			offer.Automatic = true
			return offer
		}
	}
	offer.Reason = "your FES does not boot its factory image or an older image of this channel"
	return offer
}

// softwareBlocksImage applies the software-before-image rule. A bundle built
// for the same base must accept every interface the image requires; a bundle
// for another base is held back by the new image, which then runs its own
// factory software, so it does not block.
func softwareBlocksImage(d corecatalog.OSImageDescriptor, selected software.Release) string {
	if d.Linux == nil {
		return ""
	}
	base := d.Linux.SoftwareBase
	m := selected.Manifest
	if m.Board != base.Board || m.Architecture != base.Architecture || m.BaseContract != base.BaseContract {
		return ""
	}
	if err := m.Accepts(base.Requires); err != nil {
		return "the FES software must be updated before this image: " + err.Error()
	}
	return ""
}

// OSImageOffer plans against the sources as last loaded.
func (m *Manager) OSImageOffer(ctx context.Context) (OSImageOffer, error) {
	if m.osImages == nil || m.osImageDir == "" {
		return OSImageOffer{}, errors.New("catalog manager: OS images are not managed here")
	}
	state, err := m.osImages.KitImageState(ctx)
	if err != nil {
		return OSImageOffer{}, fmt.Errorf("read kit image status: %w", err)
	}
	board := state.Status.Board
	if board == "" {
		board = appliance.Board
	}
	platform := corecatalog.OSImagePlatform(board, corecatalog.OSLinux)
	candidates := m.osImageCandidates(ctx, platform, board)
	var selected *software.Release
	var committed time.Time
	if m.software != nil {
		if status, err := m.software.KitSoftwareStatus(ctx); err == nil {
			if releases, err := m.software.KitSoftwareReleases(ctx); err == nil {
				running := status.ActiveBundle
				if !software.ValidID(running) {
					running = status.Selected
				}
				for i := range releases {
					if releases[i].ID == running {
						selected = &releases[i]
					}
					if releases[i].ID == status.FactoryBundle {
						committed, _ = factoryCommitted(releases[i].Manifest)
					}
				}
			}
		}
	}
	return PlanOSImage(state, platform, candidates, m.readOSImageTried(), selected, committed), nil
}

// osImageCandidates loads the descriptors of the official entries for
// platform, newest first. An entry whose descriptor does not load or is not
// for this kit is passed over.
func (m *Manager) osImageCandidates(ctx context.Context, platform, board string) []osImageCandidate {
	type found struct {
		src   corecatalog.Source
		entry corecatalog.OSImageV2
	}
	var entries []found
	for _, st := range m.Sources() {
		if !st.Source.Enabled || !st.Source.Official || st.Index == nil {
			continue
		}
		for _, img := range corecatalog.OSImagesFor(*st.Index, platform) {
			entries = append(entries, found{st.Source, img})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return corecatalog.OSImageNewer(entries[i].entry, entries[j].entry) })
	var out []osImageCandidate
	for _, e := range entries {
		d, err := m.remote.FetchOSImageDescriptor(ctx, e.src, e.entry)
		if err != nil {
			fmt.Fprintf(os.Stderr, "catalog manager: OS image %s: %v\n", e.entry.ID, err)
			continue
		}
		if d.Board != board || d.OS != corecatalog.OSLinux {
			continue
		}
		out = append(out, osImageCandidate{sourceID: e.src.ID, entry: e.entry, descriptor: d})
	}
	return out
}

// EnqueueOSImage downloads the offered image, checks it against its
// descriptor and stages it in the kit's release store. It does not apply it.
func (m *Manager) EnqueueOSImage(offer OSImageOffer) (JobSnapshot, error) {
	if m.osImages == nil || m.osImageDir == "" {
		return JobSnapshot{}, errors.New("catalog manager: OS images are not managed here")
	}
	if offer.State != OSImageAvailable && offer.State != OSImageFailed {
		return JobSnapshot{}, fmt.Errorf("catalog manager: no OS image to download (%s)", offer.State)
	}
	src, ok := m.sourceByID(offer.SourceID)
	if !ok || !src.Official {
		return JobSnapshot{}, fmt.Errorf("catalog manager: OS image source %q is not an official source", offer.SourceID)
	}
	d := offer.Descriptor
	if d.Linux == nil {
		return JobSnapshot{}, errors.New("catalog manager: offered image is not a Linux image")
	}
	return m.startJob(JobOSImage, offer.SourceID, offer.Entry.ID, "System image "+d.Version, func(ctx context.Context, id string) error {
		// The image streams from the catalog straight into the kit's release
		// store: a copy on the kit first would need the space twice, and the
		// prefs partition holding the catalog cache is too small for it on
		// DE10. The kit checks its release capacity before reading the body
		// and checks the image against the signed release manifest; the
		// reader checks the descriptor's SHA-256 as the last byte arrives.
		body, err := m.remote.OpenOSImagePayload(ctx, src, d)
		if err != nil {
			return err
		}
		defer body.Close()
		progress := &osImageProgress{r: body, total: d.Payload.Size, report: func(done int64) {
			phase := PhaseDownloading
			if done == d.Payload.Size {
				phase = PhaseInstalling
			}
			m.updateJobProgress(id, phase, done, d.Payload.Size)
		}}
		if _, err := m.osImages.StageKitImage(ctx, d.Linux.ReleaseManifest, d.Payload.Size, progress); err != nil {
			return fmt.Errorf("stage OS image: %w", err)
		}
		m.setJobPackageID(id, d.Payload.SHA256)
		return nil
	})
}

// osImageProgress reports bytes read every MiB and at the end.
type osImageProgress struct {
	r      io.Reader
	total  int64
	report func(done int64)
	done   int64
	last   int64
}

func (p *osImageProgress) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.done += int64(n)
	if p.done != p.last && (p.done-p.last >= 1<<20 || p.done == p.total) {
		p.last = p.done
		p.report(p.done)
	}
	return n, err
}

// ApplyOSImage reboots the kit into a trial of the staged image. It records
// the image first, so a kit that falls back from it does not retry it on
// its own.
func (m *Manager) ApplyOSImage(ctx context.Context, offer OSImageOffer) error {
	if m.osImages == nil || m.osImageDir == "" {
		return errors.New("catalog manager: OS images are not managed here")
	}
	if offer.State != OSImageStaged || !appliance.ValidHash(offer.Image()) {
		return fmt.Errorf("catalog manager: no staged OS image to apply (%s)", offer.State)
	}
	image := offer.Image()
	triedBefore := m.readOSImageTried()[image]
	if err := m.recordOSImageTried(image, true); err != nil {
		return err
	}
	err := m.osImages.ActivateKitImage(ctx, image)
	if err == nil {
		return nil
	}
	// A refused first attempt (the kit is leased, say) is not a fallback:
	// forget it so the idle rule tries again. One the kit did take stays
	// recorded, and so does an image that had already fallen back, which a
	// refused manual retry must not make automatic again.
	if triedBefore {
		return err
	}
	if state, serr := m.osImages.KitImageState(ctx); serr == nil && state.Status.Pending != image && !state.Status.Trial {
		_ = m.recordOSImageTried(image, false)
	}
	return err
}

// KitImageStatus reads the kit's boot status without touching the catalog,
// so a trial boot can be confirmed before any source has loaded.
func (m *Manager) KitImageStatus(ctx context.Context) (appliance.BootStatus, error) {
	if m.osImages == nil {
		return appliance.BootStatus{}, errors.New("catalog manager: OS images are not managed here")
	}
	state, err := m.osImages.KitImageState(ctx)
	return state.Status, err
}

// ConfirmOSImage confirms this boot's image trial once the kit is idle.
func (m *Manager) ConfirmOSImage(ctx context.Context) (appliance.BootStatus, error) {
	if m.osImages == nil {
		return appliance.BootStatus{}, errors.New("catalog manager: OS images are not managed here")
	}
	return m.osImages.ConfirmKitImage(ctx)
}

const osImageTriedFile = "tried.json"

func (m *Manager) readOSImageTried() map[string]bool {
	tried := map[string]bool{}
	raw, err := os.ReadFile(filepath.Join(m.osImageDir, osImageTriedFile))
	if err != nil {
		return tried
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		for _, image := range list {
			if appliance.ValidHash(image) {
				tried[image] = true
			}
		}
	}
	return tried
}

// recordOSImageTried keeps the last few images this kit applied. With add
// false it removes image instead.
func (m *Manager) recordOSImageTried(image string, add bool) error {
	m.osImageMu.Lock()
	defer m.osImageMu.Unlock()
	var list []string
	if raw, err := os.ReadFile(filepath.Join(m.osImageDir, osImageTriedFile)); err == nil {
		_ = json.Unmarshal(raw, &list)
	}
	var kept []string
	if add {
		kept = append(kept, image)
	}
	for _, old := range list {
		if old != image && appliance.ValidHash(old) && len(kept) < 16 {
			kept = append(kept, old)
		}
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(m.osImageDir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(m.osImageDir, osImageTriedFile+".tmp")
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.osImageDir, osImageTriedFile))
}
