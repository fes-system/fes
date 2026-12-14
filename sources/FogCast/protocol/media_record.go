package protocol

import "regexp"

var mediaRecordCoreID = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,95}$`)

// MediaRecordIdentity names one saved media record on a kit: the namespace a
// library launch of that game and immutable source disk binds. It is named
// without loading a package.
type MediaRecordIdentity struct {
	CoreID      string `json:"core_id"`
	GameID      string `json:"game_id"`
	BaseMediaID string `json:"base_media_id"`
	Unit        uint8  `json:"unit"`
}

// Unit is the record's namespace unit: 0, or PcFloppyRecordUnit for every
// fes.media.pc-floppy disk, whichever drive holds it and whatever the core id.
// It is never the drive.
func (i MediaRecordIdentity) Valid() bool {
	return mediaRecordCoreID.MatchString(i.CoreID) && ValidMediaGameID(i.GameID) && ValidateDigest(i.BaseMediaID) == nil &&
		(i.Unit == 0 || i.Unit == PcFloppyRecordUnit)
}

// MediaRecordDiscard removes a record whose file still has ExpectedRevision.
type MediaRecordDiscard struct {
	MediaRecordIdentity
	ExpectedRevision string `json:"expected_revision"`
}

func (d MediaRecordDiscard) Valid() bool {
	return d.MediaRecordIdentity.Valid() && ValidateDigest(d.ExpectedRevision) == nil
}

// MaxMediaRecordBatch bounds one batched inspection.
const MaxMediaRecordBatch = 256

const (
	MediaRecordAbsent  = "absent"
	MediaRecordPresent = "present"
	MediaRecordCorrupt = "corrupt"
)

// MediaRecord is what a kit holds for a MediaRecordIdentity. Revision is the
// digest of the record file as it stands, or "absent". A corrupt record
// still has a revision, so it can be named and discarded. Changed is true
// for a present record whose image differs from the base image: a kit saves
// a disk at Stop whether or not it was written to, so present alone does
// not mean the disk has changes.
type MediaRecord struct {
	State    string `json:"state"`
	Revision string `json:"revision"`
	Bytes    int64  `json:"bytes"`
	Changed  bool   `json:"changed"`
}

func (r MediaRecord) Valid() bool {
	switch r.State {
	case MediaRecordAbsent:
		return r.Revision == "absent" && r.Bytes == 0 && !r.Changed
	case MediaRecordPresent:
		return ValidateDigest(r.Revision) == nil && r.Bytes > 0
	case MediaRecordCorrupt:
		// An empty, oversized or non-regular record file is reported with
		// no bytes read; it must still be nameable so it can be discarded.
		return ValidateDigest(r.Revision) == nil && r.Bytes >= 0 && !r.Changed
	}
	return false
}
