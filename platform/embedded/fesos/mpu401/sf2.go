// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
)

const (
	// MinSoundFontBytes is the minimum RIFF/sfbk container header size.
	MinSoundFontBytes = 12
	// maxPdtaChunkBytes bounds each metadata subchunk to avoid runaway allocations.
	maxPdtaChunkBytes = 16 << 20

	phdrSize = 38
	pbagSize = 4
	pgenSize = 4
	instSize = 22
	ibagSize = 4
	igenSize = 4
	shdrSize = 46
)

// SF2 2.01 generator operators used by the synthesizer.
const (
	genStartAddrsOffset       uint16 = 0
	genEndAddrsOffset         uint16 = 1
	genStartLoopAddrsOffset   uint16 = 2
	genEndLoopAddrsOffset     uint16 = 3
	genStartAddrsCoarse       uint16 = 4
	genInitialFilterFc        uint16 = 8
	genInitialFilterQ         uint16 = 9
	genEndAddrsCoarse         uint16 = 12
	genPan                    uint16 = 17
	genDelayVolEnv            uint16 = 33
	genAttackVolEnv           uint16 = 34
	genHoldVolEnv             uint16 = 35
	genDecayVolEnv            uint16 = 36
	genSustainVolEnv          uint16 = 37
	genReleaseVolEnv          uint16 = 38
	genInstrument             uint16 = 41
	genKeyRange               uint16 = 43
	genVelRange               uint16 = 44
	genStartLoopAddrsCoarse   uint16 = 45
	genKeynum                 uint16 = 46
	genVelocity               uint16 = 47
	genInitialAttenuation     uint16 = 48
	genEndLoopAddrsCoarse     uint16 = 50
	genCoarseTune             uint16 = 51
	genFineTune               uint16 = 52
	genSampleID               uint16 = 53
	genSampleModes            uint16 = 54
	genScaleTuning            uint16 = 56
	genExclusiveClass         uint16 = 57
	genOverridingRootKey      uint16 = 58
)

var (
	// ErrInvalidSoundFont indicates a malformed or non-RIFF/sfbk SoundFont.
	ErrInvalidSoundFont = errors.New("mpu401: invalid SoundFont 2 file")
	// ErrSoundFontTooLarge indicates the SF2 sample pool exceeds maxSampleBytes.
	ErrSoundFontTooLarge = errors.New("mpu401: SoundFont sample data exceeds memory limit")
)

// ValidateHeader reports whether head starts with a valid RIFF/sfbk signature.
func ValidateHeader(head []byte) bool {
	return len(head) >= MinSoundFontBytes &&
		string(head[0:4]) == "RIFF" &&
		string(head[8:12]) == "sfbk"
}

// SoundFont holds pre-resolved SF2 presets and the flat 16-bit PCM sample pool.
type SoundFont struct {
	samples []int16
	presets []sf2Preset
	// index maps (uint32(bank)<<16 | uint32(preset)) -> index in presets.
	index map[uint32]int
}

type sf2Preset struct {
	bank   uint16
	preset uint16
	zones  []sf2Zone
}

type sf2Zone struct {
	keyLo, keyHi uint8
	velLo, velHi uint8

	start, end         uint32
	loopStart, loopEnd uint32
	sampleRate         uint32
	rootKey            int8
	pitchCorrection    int8

	loopMode       uint8 // 0=none, 1=continuous, 3=sustain (loop until release)
	exclusiveClass uint8
	keynum         int8 // -1 = use MIDI key
	velocity       int8 // -1 = use MIDI velocity

	coarseTune  int16
	fineTune    int16
	scaleTuning int16
	attenuation float32 // centibels
	pan         float32 // -500..+500

	filterFc float32 // cents (default 13500 = bypassed)
	filterQ  float32 // centibels

	delayVolEnv   float32 // seconds
	attackVolEnv  float32 // seconds
	holdVolEnv    float32 // seconds
	decayVolEnv   float32 // seconds
	sustainVolEnv float32 // linear 0..1
	releaseVolEnv float32 // seconds
}

// PresetCount returns the number of loaded presets.
func (sf *SoundFont) PresetCount() int {
	if sf == nil {
		return 0
	}
	return len(sf.presets)
}

// SampleCount returns the number of 16-bit mono samples in the pool.
func (sf *SoundFont) SampleCount() int {
	if sf == nil {
		return 0
	}
	return len(sf.samples)
}

// LoadFromBytes parses an in-memory SoundFont 2 file using DefaultMaxSynthSampleBytes.
func LoadFromBytes(data []byte) (*SoundFont, error) {
	return LoadFromReader(bytes.NewReader(data), int64(len(data)), DefaultMaxSynthSampleBytes)
}

// LoadFromReader sequentially parses a SoundFont 2 (RIFF/sfbk) stream without
// requiring seeking. maxSampleBytes bounds the allocated smpl PCM pool.
func LoadFromReader(r io.Reader, size int64, maxSampleBytes int64) (*SoundFont, error) {
	if r == nil || size < MinSoundFontBytes {
		return nil, fmt.Errorf("%w: size out of bounds", ErrInvalidSoundFont)
	}
	if maxSampleBytes <= 0 {
		maxSampleBytes = DefaultMaxSynthSampleBytes
	}

	var header [12]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, fmt.Errorf("%w: read header: %v", ErrInvalidSoundFont, err)
	}
	if !ValidateHeader(header[:]) {
		return nil, fmt.Errorf("%w: not RIFF/sfbk", ErrInvalidSoundFont)
	}
	riffSize := uint64(binary.LittleEndian.Uint32(header[4:8]))
	if riffSize < 4 {
		return nil, fmt.Errorf("%w: invalid RIFF size", ErrInvalidSoundFont)
	}
	// Clamp traversal to the lesser of declared RIFF payload and actual stream size.
	maxBody := riffSize - 4
	streamBody := uint64(size - 12)
	if streamBody < maxBody {
		maxBody = streamBody
	}

	var (
		samples []int16
		phdrRaw []byte
		pbagRaw []byte
		pgenRaw []byte
		instRaw []byte
		ibagRaw []byte
		igenRaw []byte
		shdrRaw []byte
	)

	skipBytes := func(n uint64) error {
		if n == 0 {
			return nil
		}
		_, err := io.CopyN(io.Discard, r, int64(n))
		return err
	}

	readChunkBytes := func(n uint32, limit uint32) ([]byte, error) {
		if n > limit {
			return nil, fmt.Errorf("%w: chunk exceeds limit (%d > %d)", ErrInvalidSoundFont, n, limit)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		return buf, nil
	}

	readSamples := func(n uint32) ([]int16, error) {
		if int64(n) > maxSampleBytes {
			return nil, fmt.Errorf("%w: %d bytes > %d", ErrSoundFontTooLarge, n, maxSampleBytes)
		}
		if n == 0 || n%2 != 0 {
			return nil, fmt.Errorf("%w: invalid smpl chunk size %d", ErrInvalidSoundFont, n)
		}
		count := int(n / 2)
		out := make([]int16, count)
		var scratch [32 << 10]byte
		pos := 0
		rem := int(n)
		for rem > 0 {
			want := len(scratch)
			if rem < want {
				want = rem
			}
			if _, err := io.ReadFull(r, scratch[:want]); err != nil {
				return nil, err
			}
			pairs := want / 2
			for i := 0; i < pairs; i++ {
				out[pos+i] = int16(binary.LittleEndian.Uint16(scratch[i*2 : i*2+2]))
			}
			pos += pairs
			rem -= want
			if runtime.GOOS == "tamago" {
				runtime.Gosched()
			}
		}
		return out, nil
	}

	var consumed uint64
	var chdr [8]byte
	for consumed+8 <= maxBody {
		if _, err := io.ReadFull(r, chdr[:]); err != nil {
			return nil, fmt.Errorf("%w: read chunk header: %v", ErrInvalidSoundFont, err)
		}
		consumed += 8
		id := string(chdr[0:4])
		csize := uint64(binary.LittleEndian.Uint32(chdr[4:8]))
		padded := csize + (csize & 1)
		if consumed+csize > maxBody {
			return nil, fmt.Errorf("%w: truncated chunk %q", ErrInvalidSoundFont, id)
		}

		if id == "LIST" {
			if csize < 4 {
				return nil, fmt.Errorf("%w: truncated LIST header", ErrInvalidSoundFont)
			}
			var ltype [4]byte
			if _, err := io.ReadFull(r, ltype[:]); err != nil {
				return nil, fmt.Errorf("%w: read LIST type: %v", ErrInvalidSoundFont, err)
			}
			listName := string(ltype[:])
			listEnd := csize - 4
			var subConsumed uint64

			switch listName {
			case "sdta":
				for subConsumed+8 <= listEnd {
					if _, err := io.ReadFull(r, chdr[:]); err != nil {
						return nil, fmt.Errorf("%w: read sdta subchunk: %v", ErrInvalidSoundFont, err)
					}
					subConsumed += 8
					subID := string(chdr[0:4])
					subSize := uint64(binary.LittleEndian.Uint32(chdr[4:8]))
					subPad := subSize & 1
					if subConsumed+subSize > listEnd {
						return nil, fmt.Errorf("%w: truncated sdta subchunk %q", ErrInvalidSoundFont, subID)
					}
					if subID == "smpl" {
						if samples != nil {
							return nil, fmt.Errorf("%w: duplicate smpl chunk", ErrInvalidSoundFont)
						}
						var err error
						samples, err = readSamples(uint32(subSize))
						if err != nil {
							return nil, err
						}
					} else {
						if err := skipBytes(subSize); err != nil {
							return nil, fmt.Errorf("%w: skip sdta subchunk %q: %v", ErrInvalidSoundFont, subID, err)
						}
					}
					if subPad != 0 && subConsumed+subSize+subPad <= listEnd {
						if err := skipBytes(subPad); err != nil {
							return nil, fmt.Errorf("%w: skip sdta pad: %v", ErrInvalidSoundFont, err)
						}
						subConsumed += subPad
					}
					subConsumed += subSize
				}
				if listEnd > subConsumed {
					if err := skipBytes(listEnd - subConsumed); err != nil {
						return nil, fmt.Errorf("%w: skip sdta tail: %v", ErrInvalidSoundFont, err)
					}
				}

			case "pdta":
				for subConsumed+8 <= listEnd {
					if _, err := io.ReadFull(r, chdr[:]); err != nil {
						return nil, fmt.Errorf("%w: read pdta subchunk: %v", ErrInvalidSoundFont, err)
					}
					subConsumed += 8
					subID := string(chdr[0:4])
					subSize := uint64(binary.LittleEndian.Uint32(chdr[4:8]))
					subPad := subSize & 1
					if subConsumed+subSize > listEnd {
						return nil, fmt.Errorf("%w: truncated pdta subchunk %q", ErrInvalidSoundFont, subID)
					}
					var target *[]byte
					switch subID {
					case "phdr":
						target = &phdrRaw
					case "pbag":
						target = &pbagRaw
					case "pgen":
						target = &pgenRaw
					case "inst":
						target = &instRaw
					case "ibag":
						target = &ibagRaw
					case "igen":
						target = &igenRaw
					case "shdr":
						target = &shdrRaw
					}
					if target != nil {
						if *target != nil {
							return nil, fmt.Errorf("%w: duplicate pdta subchunk %q", ErrInvalidSoundFont, subID)
						}
						var err error
						*target, err = readChunkBytes(uint32(subSize), maxPdtaChunkBytes)
						if err != nil {
							return nil, err
						}
					} else {
						if err := skipBytes(subSize); err != nil {
							return nil, fmt.Errorf("%w: skip pdta subchunk %q: %v", ErrInvalidSoundFont, subID, err)
						}
					}
					if subPad != 0 && subConsumed+subSize+subPad <= listEnd {
						if err := skipBytes(subPad); err != nil {
							return nil, fmt.Errorf("%w: skip pdta pad: %v", ErrInvalidSoundFont, err)
						}
						subConsumed += subPad
					}
					subConsumed += subSize
				}
				if listEnd > subConsumed {
					if err := skipBytes(listEnd - subConsumed); err != nil {
						return nil, fmt.Errorf("%w: skip pdta tail: %v", ErrInvalidSoundFont, err)
					}
				}

			default:
				if err := skipBytes(listEnd); err != nil {
					return nil, fmt.Errorf("%w: skip LIST %q: %v", ErrInvalidSoundFont, listName, err)
				}
			}
			if (csize & 1) != 0 {
				if consumed+padded <= maxBody {
					if err := skipBytes(1); err != nil {
						return nil, fmt.Errorf("%w: skip LIST pad: %v", ErrInvalidSoundFont, err)
					}
				}
			}
			consumed += padded
		} else {
			if err := skipBytes(csize); err != nil {
				return nil, fmt.Errorf("%w: skip chunk %q: %v", ErrInvalidSoundFont, id, err)
			}
			if (csize&1) != 0 && consumed+padded <= maxBody {
				if err := skipBytes(1); err != nil {
					return nil, fmt.Errorf("%w: skip chunk pad: %v", ErrInvalidSoundFont, err)
				}
			}
			consumed += padded
		}
	}

	return buildSoundFont(samples, phdrRaw, pbagRaw, pgenRaw, instRaw, ibagRaw, igenRaw, shdrRaw)
}

type rawGen struct {
	oper   uint16
	amount uint16
}

type rawBag struct {
	genNdx uint16
}

type rawPhdr struct {
	preset uint16
	bank   uint16
	bagNdx uint16
}

type rawInst struct {
	bagNdx uint16
}

type rawShdr struct {
	start, end         uint32
	loopStart, loopEnd uint32
	sampleRate         uint32
	originalPitch      uint8
	pitchCorrection    int8
	sampleType         uint16
}

func parseGens(raw []byte, wantSize int) ([]rawGen, error) {
	if len(raw) < wantSize || len(raw)%wantSize != 0 {
		return nil, fmt.Errorf("%w: invalid generator chunk length %d", ErrInvalidSoundFont, len(raw))
	}
	n := len(raw) / wantSize
	out := make([]rawGen, n)
	for i := 0; i < n; i++ {
		off := i * wantSize
		out[i] = rawGen{
			oper:   binary.LittleEndian.Uint16(raw[off : off+2]),
			amount: binary.LittleEndian.Uint16(raw[off+2 : off+4]),
		}
	}
	return out, nil
}

func parseBags(raw []byte, wantSize int) ([]rawBag, error) {
	if len(raw) < wantSize || len(raw)%wantSize != 0 {
		return nil, fmt.Errorf("%w: invalid bag chunk length %d", ErrInvalidSoundFont, len(raw))
	}
	n := len(raw) / wantSize
	out := make([]rawBag, n)
	for i := 0; i < n; i++ {
		off := i * wantSize
		out[i] = rawBag{genNdx: binary.LittleEndian.Uint16(raw[off : off+2])}
	}
	return out, nil
}

func defaultZone() sf2Zone {
	return sf2Zone{
		keyLo:         0,
		keyHi:         127,
		velLo:         0,
		velHi:         127,
		rootKey:       -1,
		keynum:        -1,
		velocity:      -1,
		scaleTuning:   100,
		filterFc:      13500,
		delayVolEnv:   timecentsToSec(-12000),
		attackVolEnv:  timecentsToSec(-12000),
		holdVolEnv:    timecentsToSec(-12000),
		decayVolEnv:   timecentsToSec(-12000),
		sustainVolEnv: 1.0,
		releaseVolEnv: timecentsToSec(-12000),
	}
}

func timecentsToSec(tc int16) float32 {
	if tc <= -32767 {
		return 0
	}
	s := math.Pow(2.0, float64(tc)/1200.0)
	if s < 0.0001 {
		return 0
	}
	if s > 100.0 {
		return 100.0
	}
	return float32(s)
}

func sustainCBToLinear(cb int16) float32 {
	if cb <= 0 {
		return 1.0
	}
	if cb >= 1440 {
		return 0.0
	}
	// SF2 sustainVolEnv is centibels of attenuation (0 = 0 dB, 1440 = -144 dB).
	return float32(math.Pow(10.0, float64(-cb)/200.0))
}

func applyInstGen(z *sf2Zone, g rawGen, rawStartOff, rawEndOff, rawLoopStartOff, rawLoopEndOff *int64) {
	s16 := int16(g.amount)
	switch g.oper {
	case genStartAddrsOffset:
		*rawStartOff += int64(s16)
	case genStartAddrsCoarse:
		*rawStartOff += int64(s16) * 32768
	case genEndAddrsOffset:
		*rawEndOff += int64(s16)
	case genEndAddrsCoarse:
		*rawEndOff += int64(s16) * 32768
	case genStartLoopAddrsOffset:
		*rawLoopStartOff += int64(s16)
	case genStartLoopAddrsCoarse:
		*rawLoopStartOff += int64(s16) * 32768
	case genEndLoopAddrsOffset:
		*rawLoopEndOff += int64(s16)
	case genEndLoopAddrsCoarse:
		*rawLoopEndOff += int64(s16) * 32768
	case genInitialFilterFc:
		z.filterFc = float32(s16)
	case genInitialFilterQ:
		z.filterQ = float32(s16)
	case genPan:
		z.pan = float32(s16)
	case genDelayVolEnv:
		z.delayVolEnv = timecentsToSec(s16)
	case genAttackVolEnv:
		z.attackVolEnv = timecentsToSec(s16)
	case genHoldVolEnv:
		z.holdVolEnv = timecentsToSec(s16)
	case genDecayVolEnv:
		z.decayVolEnv = timecentsToSec(s16)
	case genSustainVolEnv:
		z.sustainVolEnv = sustainCBToLinear(s16)
	case genReleaseVolEnv:
		z.releaseVolEnv = timecentsToSec(s16)
	case genKeyRange:
		lo := uint8(g.amount & 0xff)
		hi := uint8(g.amount >> 8)
		if lo > hi {
			lo, hi = hi, lo
		}
		z.keyLo, z.keyHi = lo, hi
	case genVelRange:
		lo := uint8(g.amount & 0xff)
		hi := uint8(g.amount >> 8)
		if lo > hi {
			lo, hi = hi, lo
		}
		z.velLo, z.velHi = lo, hi
	case genKeynum:
		if s16 >= 0 && s16 <= 127 {
			z.keynum = int8(s16)
		}
	case genVelocity:
		if s16 >= 0 && s16 <= 127 {
			z.velocity = int8(s16)
		}
	case genInitialAttenuation:
		z.attenuation = float32(s16)
	case genCoarseTune:
		z.coarseTune = s16
	case genFineTune:
		z.fineTune = s16
	case genSampleModes:
		z.loopMode = uint8(g.amount & 3)
	case genScaleTuning:
		z.scaleTuning = s16
	case genExclusiveClass:
		z.exclusiveClass = uint8(g.amount & 0xff)
	case genOverridingRootKey:
		if s16 >= 0 && s16 <= 127 {
			z.rootKey = int8(s16)
		}
	}
}

type presetMod struct {
	hasKeyRange bool
	keyLo       uint8
	keyHi       uint8
	hasVelRange bool
	velLo       uint8
	velHi       uint8

	coarseTune  int16
	fineTune    int16
	scaleTuning int16
	attenuation float32
	pan         float32
	filterFc    float32
	filterQ     float32

	delayTC   int16
	attackTC  int16
	holdTC    int16
	decayTC   int16
	sustainCB int16
	releaseTC int16
}

func applyPresetGen(m *presetMod, g rawGen) {
	s16 := int16(g.amount)
	switch g.oper {
	case genKeyRange:
		lo := uint8(g.amount & 0xff)
		hi := uint8(g.amount >> 8)
		if lo > hi {
			lo, hi = hi, lo
		}
		m.hasKeyRange = true
		m.keyLo, m.keyHi = lo, hi
	case genVelRange:
		lo := uint8(g.amount & 0xff)
		hi := uint8(g.amount >> 8)
		if lo > hi {
			lo, hi = hi, lo
		}
		m.hasVelRange = true
		m.velLo, m.velHi = lo, hi
	case genInitialFilterFc:
		m.filterFc += float32(s16)
	case genInitialFilterQ:
		m.filterQ += float32(s16)
	case genPan:
		m.pan += float32(s16)
	case genDelayVolEnv:
		m.delayTC += s16
	case genAttackVolEnv:
		m.attackTC += s16
	case genHoldVolEnv:
		m.holdTC += s16
	case genDecayVolEnv:
		m.decayTC += s16
	case genSustainVolEnv:
		m.sustainCB += s16
	case genReleaseVolEnv:
		m.releaseTC += s16
	case genInitialAttenuation:
		m.attenuation += float32(s16)
	case genCoarseTune:
		m.coarseTune += s16
	case genFineTune:
		m.fineTune += s16
	case genScaleTuning:
		m.scaleTuning += s16
	}
}

func mulTimecents(baseSec float32, deltaTC int16) float32 {
	if deltaTC == 0 || baseSec <= 0 {
		return baseSec
	}
	v := float64(baseSec) * math.Pow(2.0, float64(deltaTC)/1200.0)
	if v < 0.0001 {
		return 0
	}
	if v > 100.0 {
		return 100.0
	}
	return float32(v)
}

func buildSoundFont(samples []int16, phdrRaw, pbagRaw, pgenRaw, instRaw, ibagRaw, igenRaw, shdrRaw []byte) (*SoundFont, error) {
	if len(samples) == 0 {
		return nil, fmt.Errorf("%w: missing sdta/smpl chunk", ErrInvalidSoundFont)
	}
	if len(phdrRaw) < phdrSize || len(phdrRaw)%phdrSize != 0 ||
		len(instRaw) < instSize || len(instRaw)%instSize != 0 ||
		len(shdrRaw) < shdrSize || len(shdrRaw)%shdrSize != 0 {
		return nil, fmt.Errorf("%w: missing or malformed pdta header chunks", ErrInvalidSoundFont)
	}
	pbags, err := parseBags(pbagRaw, pbagSize)
	if err != nil {
		return nil, err
	}
	pgens, err := parseGens(pgenRaw, pgenSize)
	if err != nil {
		return nil, err
	}
	ibags, err := parseBags(ibagRaw, ibagSize)
	if err != nil {
		return nil, err
	}
	igens, err := parseGens(igenRaw, igenSize)
	if err != nil {
		return nil, err
	}

	numPhdr := len(phdrRaw) / phdrSize
	phdrs := make([]rawPhdr, numPhdr)
	for i := 0; i < numPhdr; i++ {
		off := i * phdrSize
		phdrs[i] = rawPhdr{
			preset: binary.LittleEndian.Uint16(phdrRaw[off+20 : off+22]),
			bank:   binary.LittleEndian.Uint16(phdrRaw[off+22 : off+24]),
			bagNdx: binary.LittleEndian.Uint16(phdrRaw[off+24 : off+26]),
		}
	}

	numInst := len(instRaw) / instSize
	insts := make([]rawInst, numInst)
	for i := 0; i < numInst; i++ {
		off := i * instSize
		insts[i] = rawInst{bagNdx: binary.LittleEndian.Uint16(instRaw[off+20 : off+22])}
	}

	numShdr := len(shdrRaw) / shdrSize
	shdrs := make([]rawShdr, numShdr)
	for i := 0; i < numShdr; i++ {
		off := i * shdrSize
		shdrs[i] = rawShdr{
			start:           binary.LittleEndian.Uint32(shdrRaw[off+20 : off+24]),
			end:             binary.LittleEndian.Uint32(shdrRaw[off+24 : off+28]),
			loopStart:       binary.LittleEndian.Uint32(shdrRaw[off+28 : off+32]),
			loopEnd:         binary.LittleEndian.Uint32(shdrRaw[off+32 : off+36]),
			sampleRate:      binary.LittleEndian.Uint32(shdrRaw[off+36 : off+40]),
			originalPitch:   shdrRaw[off+40],
			pitchCorrection: int8(shdrRaw[off+41]),
			sampleType:      binary.LittleEndian.Uint16(shdrRaw[off+44 : off+46]),
		}
	}

	// Pre-resolve instrument zones.
	sampleLen := uint32(len(samples))
	instZones := make([][]sf2Zone, numInst-1)
	for i := 0; i < numInst-1; i++ {
		bStart := int(insts[i].bagNdx)
		bEnd := int(insts[i+1].bagNdx)
		if bStart > bEnd || bEnd > len(ibags)-1 {
			continue
		}
		var (
			hasGlobal        bool
			globalBase       = defaultZone()
			gStartOff        int64
			gEndOff          int64
			gLoopStartOff    int64
			gLoopEndOff      int64
		)
		for b := bStart; b < bEnd; b++ {
			gBegin := int(ibags[b].genNdx)
			gEnd := int(ibags[b+1].genNdx)
			if gBegin > gEnd || gEnd > len(igens) {
				continue
			}
			z := defaultZone()
			var startOff, endOff, loopStartOff, loopEndOff int64
			if hasGlobal {
				z = globalBase
				startOff, endOff = gStartOff, gEndOff
				loopStartOff, loopEndOff = gLoopStartOff, gLoopEndOff
			}
			hasSample := false
			var sampleID int
			for g := gBegin; g < gEnd; g++ {
				if igens[g].oper == genSampleID {
					hasSample = true
					sampleID = int(igens[g].amount)
					break // SF2 2.01: sampleID terminates the zone generator list.
				}
				applyInstGen(&z, igens[g], &startOff, &endOff, &loopStartOff, &loopEndOff)
			}
			if !hasSample {
				if b == bStart {
					hasGlobal = true
					globalBase = z
					gStartOff, gEndOff = startOff, endOff
					gLoopStartOff, gLoopEndOff = loopStartOff, loopEndOff
				}
				continue
			}
			if sampleID < 0 || sampleID >= numShdr-1 {
				continue
			}
			sh := shdrs[sampleID]
			// Skip ROM samples (bit 15 set).
			if sh.sampleType&0x8000 != 0 || sh.sampleRate == 0 {
				continue
			}
			s := int64(sh.start) + startOff
			e := int64(sh.end) + endOff
			ls := int64(sh.loopStart) + loopStartOff
			le := int64(sh.loopEnd) + loopEndOff
			if s < 0 {
				s = 0
			}
			if e > int64(sampleLen) {
				e = int64(sampleLen)
			}
			if s >= e {
				continue
			}
			if ls < s {
				ls = s
			}
			if le > e {
				le = e
			}
			if (z.loopMode == 1 || z.loopMode == 3) && ls >= le {
				z.loopMode = 0
			}
			z.start = uint32(s)
			z.end = uint32(e)
			z.loopStart = uint32(ls)
			z.loopEnd = uint32(le)
			z.sampleRate = sh.sampleRate
			if z.rootKey < 0 {
				if sh.originalPitch <= 127 {
					z.rootKey = int8(sh.originalPitch)
				} else {
					z.rootKey = 60
				}
			}
			z.pitchCorrection = sh.pitchCorrection
			instZones[i] = append(instZones[i], z)
		}
	}

	sf := &SoundFont{
		samples: samples,
		presets: make([]sf2Preset, 0, numPhdr-1),
		index:   make(map[uint32]int, numPhdr-1),
	}

	for p := 0; p < numPhdr-1; p++ {
		bStart := int(phdrs[p].bagNdx)
		bEnd := int(phdrs[p+1].bagNdx)
		if bStart > bEnd || bEnd > len(pbags)-1 {
			continue
		}
		var (
			hasGlobal bool
			globalMod presetMod
			zones     []sf2Zone
		)
		for b := bStart; b < bEnd; b++ {
			gBegin := int(pbags[b].genNdx)
			gEnd := int(pbags[b+1].genNdx)
			if gBegin > gEnd || gEnd > len(pgens) {
				continue
			}
			var pm presetMod
			if hasGlobal {
				pm = globalMod
			}
			hasInst := false
			var instID int
			for g := gBegin; g < gEnd; g++ {
				if pgens[g].oper == genInstrument {
					hasInst = true
					instID = int(pgens[g].amount)
					break // SF2 2.01: instrument terminates the preset zone generator list.
				}
				applyPresetGen(&pm, pgens[g])
			}
			if !hasInst {
				if b == bStart {
					hasGlobal = true
					globalMod = pm
				}
				continue
			}
			if instID < 0 || instID >= len(instZones) {
				continue
			}
			for _, iz := range instZones[instID] {
				z := iz
				if pm.hasKeyRange {
					if pm.keyLo > z.keyLo {
						z.keyLo = pm.keyLo
					}
					if pm.keyHi < z.keyHi {
						z.keyHi = pm.keyHi
					}
					if z.keyLo > z.keyHi {
						continue
					}
				}
				if pm.hasVelRange {
					if pm.velLo > z.velLo {
						z.velLo = pm.velLo
					}
					if pm.velHi < z.velHi {
						z.velHi = pm.velHi
					}
					if z.velLo > z.velHi {
						continue
					}
				}
				z.coarseTune += pm.coarseTune
				z.fineTune += pm.fineTune
				z.scaleTuning += pm.scaleTuning
				z.attenuation += pm.attenuation
				z.pan += pm.pan
				if z.pan < -500 {
					z.pan = -500
				} else if z.pan > 500 {
					z.pan = 500
				}
				z.filterFc += pm.filterFc
				z.filterQ += pm.filterQ
				z.delayVolEnv = mulTimecents(z.delayVolEnv, pm.delayTC)
				z.attackVolEnv = mulTimecents(z.attackVolEnv, pm.attackTC)
				z.holdVolEnv = mulTimecents(z.holdVolEnv, pm.holdTC)
				z.decayVolEnv = mulTimecents(z.decayVolEnv, pm.decayTC)
				z.releaseVolEnv = mulTimecents(z.releaseVolEnv, pm.releaseTC)
				if pm.sustainCB != 0 {
					z.sustainVolEnv *= sustainCBToLinear(pm.sustainCB)
				}
				zones = append(zones, z)
			}
		}
		if len(zones) == 0 {
			continue
		}
		key := (uint32(phdrs[p].bank) << 16) | uint32(phdrs[p].preset)
		if _, exists := sf.index[key]; !exists {
			sf.index[key] = len(sf.presets)
			sf.presets = append(sf.presets, sf2Preset{
				bank:   phdrs[p].bank,
				preset: phdrs[p].preset,
				zones:  zones,
			})
		}
	}

	if len(sf.presets) == 0 {
		return nil, fmt.Errorf("%w: no playable presets found", ErrInvalidSoundFont)
	}
	return sf, nil
}

func (sf *SoundFont) lookupPreset(bank, preset uint16) *sf2Preset {
	if sf == nil || len(sf.presets) == 0 {
		return nil
	}
	if idx, ok := sf.index[(uint32(bank)<<16)|uint32(preset)]; ok {
		return &sf.presets[idx]
	}
	if bank == 128 {
		if idx, ok := sf.index[(uint32(128)<<16)|0]; ok {
			return &sf.presets[idx]
		}
	}
	if idx, ok := sf.index[uint32(preset)]; ok {
		return &sf.presets[idx]
	}
	if idx, ok := sf.index[0]; ok {
		return &sf.presets[idx]
	}
	return &sf.presets[0]
}
