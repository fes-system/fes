// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

import "math"

const (
	// DefaultSampleRate matches Linux TsfMpu401Sink (48 kHz).
	DefaultSampleRate = 48000
	// DefaultMaxVoices matches Linux TsfMpu401Sink (32 voices).
	DefaultMaxVoices = 32
	// DefaultGainDB matches Linux TsfMpu401Sink (-3.0 dB headroom).
	DefaultGainDB = -3.0

	synthSubBlock = 64
	maxSysExBytes = 64
)

type envStage uint8

const (
	envOff envStage = iota
	envDelay
	envAttack
	envHold
	envDecay
	envSustain
	envRelease
)

var (
	gmResetSysEx = [...]byte{0xf0, 0x7e, 0x7f, 0x09, 0x01, 0xf7}
	gsResetSysEx = [...]byte{0xf0, 0x41, 0x10, 0x42, 0x12, 0x40, 0x00, 0x7f, 0x00, 0x41, 0xf7}
	xgResetSysEx = [...]byte{0xf0, 0x43, 0x10, 0x4c, 0x00, 0x00, 0x7e, 0x00, 0xf7}
)

type midiChannel struct {
	bank       uint16
	bankMSB    uint8
	bankLSB    uint8
	preset     uint8
	volume     float32
	expression float32
	pan        float32 // 0..1 (0.5 center)
	pitchWheel uint16
	pitchRange float32 // semitones
	rpn        uint16
	sustain    bool
}

type voice struct {
	active    bool
	channel   uint8
	key       uint8
	held      bool
	sustained bool
	age       uint64
	noteID    uint64

	zone sf2Zone

	pos        float64
	phaseStep  float64
	baseSemis  float32
	sampleScale float64
	velGain    float32
	attenGain  float32
	noteGain   float32

	env      envStage
	envLevel float32
	envCount int
	envStep  float32
	sustain  float32

	// 2-pole low-pass biquad state.
	filterOn bool
	b0, b1   float32
	b2       float32
	a1, a2   float32
	x1, x2   float32
	y1, y2   float32
}

// SynthSink is a pure-Go 48 kHz stereo General MIDI SoundFont 2 synthesizer
// implementing Sink with zero heap allocations during RenderPcm.
type SynthSink struct {
	sf         *SoundFont
	sampleRate float64
	masterGain float32

	channels   [16]midiChannel
	voices     [DefaultMaxVoices]voice
	nextAge    uint64
	nextNoteID uint64

	runningStatus byte
	expectedData  uint8
	dataCount     uint8
	dataBuf       [2]byte
	inSysEx       bool
	sysExLen      int
	sysExBuf      [maxSysExBytes]byte

	mixBuf [DefaultMaxPcmFrames * 2]float32
	dynMix []float32
}

// NewSynthSink creates a SynthSink backed by sf using the Linux parity defaults
// (48 kHz stereo interleaved, 32 voices, -3.0 dB gain).
func NewSynthSink(sf *SoundFont) *SynthSink {
	s := &SynthSink{
		sf:         sf,
		sampleRate: DefaultSampleRate,
		masterGain: float32(math.Pow(10.0, DefaultGainDB/20.0)),
	}
	s.Reset()
	return s
}

// HasAudio reports whether a playable SoundFont is attached.
func (s *SynthSink) HasAudio() bool {
	return s != nil && s.sf != nil && len(s.sf.presets) > 0
}

// ActiveVoices returns the count of currently sounding voices.
func (s *SynthSink) ActiveVoices() int {
	n := 0
	for i := range s.voices {
		if s.voices[i].active {
			n++
		}
	}
	return n
}

func (s *SynthSink) resetChannels() {
	for i := range s.voices {
		s.voices[i] = voice{}
	}
	for ch := 0; ch < 16; ch++ {
		bank := uint16(0)
		if ch == 9 {
			bank = 128
		}
		s.channels[ch] = midiChannel{
			bank:       bank,
			bankMSB:    uint8(bank),
			preset:     0,
			volume:     100.0 / 127.0,
			expression: 1.0,
			pan:        0.5,
			pitchWheel: 8192,
			pitchRange: 2.0,
			rpn:        0x3fff,
		}
	}
}

// Reset stops all voices, resets all 16 MIDI channels, and clears parser state.
func (s *SynthSink) Reset() {
	s.resetChannels()
	s.runningStatus = 0
	s.expectedData = 0
	s.dataCount = 0
	s.dataBuf = [2]byte{}
	s.inSysEx = false
	s.sysExLen = 0
}

func channelMessageDataBytes(status byte) uint8 {
	switch status & 0xf0 {
	case 0x80, 0x90, 0xa0, 0xb0, 0xe0:
		return 2
	case 0xc0, 0xd0:
		return 1
	default:
		return 0
	}
}

// OnMidiTx parses one MIDI 1.0 byte from the MPU-401 TX stream.
func (s *SynthSink) OnMidiTx(ev TxEvent) {
	b := ev.Byte
	// Real-Time bytes never disturb running status or SysEx collection.
	if b >= 0xf8 {
		return
	}
	if s.inSysEx {
		if b == 0xf7 {
			if s.sysExLen < len(s.sysExBuf) {
				s.sysExBuf[s.sysExLen] = b
				s.sysExLen++
			}
			s.handleSysExEnd()
			s.inSysEx = false
			s.sysExLen = 0
			return
		}
		if b >= 0x80 {
			// Non-realtime status aborts SysEx per MIDI 1.0.
			s.inSysEx = false
			s.sysExLen = 0
		} else {
			if s.sysExLen < len(s.sysExBuf) {
				s.sysExBuf[s.sysExLen] = b
				s.sysExLen++
			} else {
				// Mark overflow so truncated SysEx cannot match a reset sequence.
				s.sysExLen = len(s.sysExBuf) + 1
			}
			return
		}
	}
	if b >= 0x80 {
		s.dataCount = 0
		if b == 0xf0 {
			s.runningStatus = 0
			s.expectedData = 0
			s.inSysEx = true
			s.sysExBuf[0] = 0xf0
			s.sysExLen = 1
			return
		}
		if b >= 0xf1 {
			s.runningStatus = 0
			switch b {
			case 0xf1, 0xf3:
				s.expectedData = 1
			case 0xf2:
				s.expectedData = 2
			default:
				s.expectedData = 0
			}
			return
		}
		s.runningStatus = b
		s.expectedData = channelMessageDataBytes(b)
		return
	}
	if s.expectedData == 0 {
		return
	}
	if s.runningStatus == 0 {
		// Consuming System Common data bytes.
		s.dataCount++
		if s.dataCount >= s.expectedData {
			s.dataCount = 0
			s.expectedData = 0
		}
		return
	}
	s.dataBuf[s.dataCount] = b
	s.dataCount++
	if s.dataCount >= s.expectedData {
		s.dataCount = 0
		d2 := byte(0)
		if s.expectedData >= 2 {
			d2 = s.dataBuf[1]
		}
		s.handleChannelMessage(s.runningStatus, s.dataBuf[0], d2)
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *SynthSink) handleSysExEnd() {
	msg := s.sysExBuf[:min(s.sysExLen, len(s.sysExBuf))]
	if s.sysExLen == len(gmResetSysEx) && bytesEqual(msg, gmResetSysEx[:]) ||
		s.sysExLen == len(gsResetSysEx) && bytesEqual(msg, gsResetSysEx[:]) ||
		s.sysExLen == len(xgResetSysEx) && bytesEqual(msg, xgResetSysEx[:]) {
		s.resetChannels()
	}
}

func (s *SynthSink) handleChannelMessage(status, data1, data2 byte) {
	ch := int(status & 0x0f)
	d1 := data1 & 0x7f
	d2 := data2 & 0x7f
	switch status & 0xf0 {
	case 0x80:
		s.noteOff(ch, d1)
	case 0x90:
		if d2 > 0 {
			s.noteOn(ch, d1, d2)
		} else {
			s.noteOff(ch, d1)
		}
	case 0xb0:
		s.controlChange(ch, d1, d2)
	case 0xc0:
		c := &s.channels[ch]
		c.preset = d1
		if ch == 9 {
			c.bank = 128
		}
	case 0xe0:
		wheel := uint16(d2)<<7 | uint16(d1)
		s.channels[ch].pitchWheel = wheel
		s.updateChannelPitch(ch)
	}
}

func (s *SynthSink) controlChange(ch int, cc, val byte) {
	c := &s.channels[ch]
	switch cc {
	case 0: // Bank Select MSB
		if ch == 9 {
			c.bank = 128
			c.bankMSB = 128
		} else {
			c.bankMSB = val
			c.bank = uint16(val)
		}
	case 32: // Bank Select LSB
		c.bankLSB = val
	case 6: // Data Entry MSB (RPN 0 = Pitch Bend Sensitivity)
		if c.rpn == 0 {
			frac := c.pitchRange - float32(int(c.pitchRange))
			c.pitchRange = float32(val) + frac
			s.updateChannelPitch(ch)
		}
	case 38: // Data Entry LSB
		if c.rpn == 0 {
			c.pitchRange = float32(int(c.pitchRange)) + float32(val)/100.0
			s.updateChannelPitch(ch)
		}
	case 7: // Channel Volume
		c.volume = float32(val) / 127.0
	case 10: // Pan
		c.pan = float32(val) / 127.0
	case 11: // Expression
		c.expression = float32(val) / 127.0
	case 64: // Sustain Pedal
		down := val >= 64
		if c.sustain && !down {
			for i := range s.voices {
				v := &s.voices[i]
				if v.active && int(v.channel) == ch && v.sustained {
					v.sustained = false
					s.enterRelease(v)
				}
			}
		}
		c.sustain = down
	case 100: // RPN LSB
		c.rpn = (c.rpn & 0x3f80) | uint16(val)
	case 101: // RPN MSB
		c.rpn = (c.rpn & 0x007f) | (uint16(val) << 7)
	case 120: // All Sound Off
		for i := range s.voices {
			if s.voices[i].active && int(s.voices[i].channel) == ch {
				s.voices[i].active = false
			}
		}
	case 121: // Reset All Controllers
		c.expression = 1.0
		c.sustain = false
		c.pitchWheel = 8192
		c.pitchRange = 2.0
		c.rpn = 0x3fff
		for i := range s.voices {
			v := &s.voices[i]
			if v.active && int(v.channel) == ch && v.sustained {
				v.sustained = false
				s.enterRelease(v)
			}
		}
		s.updateChannelPitch(ch)
	case 123: // All Notes Off
		for i := range s.voices {
			v := &s.voices[i]
			if v.active && int(v.channel) == ch && v.held {
				v.held = false
				if c.sustain {
					v.sustained = true
				} else {
					s.enterRelease(v)
				}
			}
		}
	}
}

func (s *SynthSink) updateChannelPitch(ch int) {
	c := &s.channels[ch]
	bend := (float32(c.pitchWheel) - 8192.0) / 8192.0 * c.pitchRange
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && int(v.channel) == ch {
			v.phaseStep = v.sampleScale * math.Pow(2.0, float64(v.baseSemis+bend)/12.0)
		}
	}
}

func (s *SynthSink) allocVoice() *voice {
	bestIdx := 0
	bestReleasing := false
	bestLevel := float32(2.0)
	var oldest uint64 = math.MaxUint64
	for i := range s.voices {
		v := &s.voices[i]
		if !v.active {
			return v
		}
		releasing := v.env == envRelease
		if releasing {
			if !bestReleasing || v.envLevel < bestLevel {
				bestReleasing = true
				bestLevel = v.envLevel
				bestIdx = i
			}
		} else if !bestReleasing && v.age < oldest {
			oldest = v.age
			bestIdx = i
		}
	}
	return &s.voices[bestIdx]
}

func (s *SynthSink) enterRelease(v *voice) {
	if !v.active || v.env == envRelease || v.env == envOff {
		return
	}
	v.env = envRelease
	relFrames := float32(v.zone.releaseVolEnv * float32(s.sampleRate))
	if relFrames < 1 {
		v.active = false
		v.env = envOff
		v.envLevel = 0
		return
	}
	v.envCount = int(relFrames)
	v.envStep = -v.envLevel / relFrames
}

func (s *SynthSink) configureFilter(v *voice) {
	if v.zone.filterFc >= 13500 {
		v.filterOn = false
		return
	}
	// SF2 cutoff is absolute cents above 8.176 Hz.
	fc := 8.176 * math.Pow(2.0, float64(v.zone.filterFc)/1200.0)
	nyq := s.sampleRate * 0.45
	if fc >= nyq {
		v.filterOn = false
		return
	}
	if fc < 20 {
		fc = 20
	}
	qDB := float64(v.zone.filterQ) / 10.0
	if qDB < 0 {
		qDB = 0
	} else if qDB > 24 {
		qDB = 24
	}
	// Convert Q from dB to linear resonance factor.
	q := math.Pow(10.0, qDB/20.0) * 0.70710678
	w0 := 2.0 * math.Pi * fc / s.sampleRate
	cosW0 := math.Cos(w0)
	sinW0 := math.Sin(w0)
	alpha := sinW0 / (2.0 * q)
	invA0 := 1.0 / (1.0 + alpha)
	v.b0 = float32(((1.0 - cosW0) * 0.5) * invA0)
	v.b1 = float32((1.0 - cosW0) * invA0)
	v.b2 = v.b0
	v.a1 = float32((-2.0 * cosW0) * invA0)
	v.a2 = float32((1.0 - alpha) * invA0)
	v.x1, v.x2, v.y1, v.y2 = 0, 0, 0, 0
	v.filterOn = true
}

func (s *SynthSink) noteOn(ch int, key, vel byte) {
	if s.sf == nil {
		return
	}
	c := &s.channels[ch]
	preset := s.sf.lookupPreset(c.bank, uint16(c.preset))
	if preset == nil {
		return
	}
	bend := (float32(c.pitchWheel) - 8192.0) / 8192.0 * c.pitchRange
	s.nextNoteID++
	noteID := s.nextNoteID
	for zi := range preset.zones {
		z := preset.zones[zi]
		if key < z.keyLo || key > z.keyHi || vel < z.velLo || vel > z.velHi {
			continue
		}
		if z.exclusiveClass != 0 {
			for i := range s.voices {
				if s.voices[i].active && int(s.voices[i].channel) == ch && s.voices[i].zone.exclusiveClass == z.exclusiveClass {
					s.voices[i].active = false
				}
			}
		}
		v := s.allocVoice()
		s.nextAge++
		effKey := float32(key)
		if z.keynum >= 0 {
			effKey = float32(z.keynum)
		}
		effVel := float32(vel)
		if z.velocity >= 0 {
			effVel = float32(z.velocity)
		}
		velNorm := effVel / 127.0
		// SF2 uses a concave velocity-to-attenuation curve (~vel^2 amplitude).
		velGain := velNorm * velNorm
		attenGain := float32(math.Pow(10.0, float64(-z.attenuation)/200.0))

		scale := float32(z.scaleTuning) / 100.0
		baseSemis := (effKey-float32(z.rootKey))*scale + float32(z.coarseTune) + float32(z.fineTune+int16(z.pitchCorrection))/100.0
		sampleScale := float64(z.sampleRate) / s.sampleRate

		*v = voice{
			active:      true,
			channel:     uint8(ch),
			key:         key,
			held:        true,
			age:         s.nextAge,
			noteID:      noteID,
			zone:        z,
			pos:         float64(z.start),
			baseSemis:   baseSemis,
			sampleScale: sampleScale,
			phaseStep:   sampleScale * math.Pow(2.0, float64(baseSemis+bend)/12.0),
			velGain:     velGain,
			attenGain:   attenGain,
			noteGain:    velGain * attenGain,
			sustain:     z.sustainVolEnv,
		}
		s.configureFilter(v)
		s.startEnvelope(v)
	}
}

func (s *SynthSink) startEnvelope(v *voice) {
	sr := float32(s.sampleRate)
	if frames := int(v.zone.delayVolEnv * sr); frames > 0 {
		v.env = envDelay
		v.envLevel = 0
		v.envCount = frames
		v.envStep = 0
		return
	}
	s.enterAttack(v)
}

func (s *SynthSink) enterAttack(v *voice) {
	frames := int(v.zone.attackVolEnv * float32(s.sampleRate))
	if frames <= 0 {
		v.envLevel = 1.0
		s.enterHold(v)
		return
	}
	v.env = envAttack
	v.envLevel = 0
	v.envCount = frames
	v.envStep = 1.0 / float32(frames)
}

func (s *SynthSink) enterHold(v *voice) {
	frames := int(v.zone.holdVolEnv * float32(s.sampleRate))
	if frames <= 0 {
		s.enterDecay(v)
		return
	}
	v.env = envHold
	v.envLevel = 1.0
	v.envCount = frames
	v.envStep = 0
}

func (s *SynthSink) enterDecay(v *voice) {
	frames := int(v.zone.decayVolEnv * float32(s.sampleRate))
	if frames <= 0 || v.sustain >= 1.0 {
		v.envLevel = v.sustain
		v.env = envSustain
		v.envCount = 0
		v.envStep = 0
		return
	}
	v.env = envDecay
	v.envLevel = 1.0
	v.envCount = frames
	v.envStep = (v.sustain - 1.0) / float32(frames)
}

func (s *SynthSink) stepEnvelope(v *voice, frames int) {
	if !v.active {
		return
	}
	rem := frames
	for rem > 0 && v.active {
		switch v.env {
		case envDelay:
			n := min(rem, v.envCount)
			v.envCount -= n
			rem -= n
			if v.envCount <= 0 {
				s.enterAttack(v)
			}
		case envAttack:
			n := min(rem, v.envCount)
			v.envLevel += v.envStep * float32(n)
			v.envCount -= n
			rem -= n
			if v.envCount <= 0 {
				v.envLevel = 1.0
				s.enterHold(v)
			}
		case envHold:
			n := min(rem, v.envCount)
			v.envCount -= n
			rem -= n
			if v.envCount <= 0 {
				s.enterDecay(v)
			}
		case envDecay:
			n := min(rem, v.envCount)
			v.envLevel += v.envStep * float32(n)
			v.envCount -= n
			rem -= n
			if v.envCount <= 0 {
				v.envLevel = v.sustain
				v.env = envSustain
			}
		case envSustain:
			if v.sustain <= 0.0001 {
				v.active = false
				v.env = envOff
			}
			return
		case envRelease:
			n := min(rem, v.envCount)
			v.envLevel += v.envStep * float32(n)
			v.envCount -= n
			rem -= n
			if v.envCount <= 0 || v.envLevel <= 0.0001 {
				v.envLevel = 0
				v.env = envOff
				v.active = false
			}
		default:
			v.active = false
			return
		}
	}
}

func (s *SynthSink) noteOff(ch int, key byte) {
	// Release only the oldest held note instance (and all its layered zones),
	// matching Linux tsf_channel_note_off.
	var targetID uint64
	var oldestAge uint64 = math.MaxUint64
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && int(v.channel) == ch && v.key == key && v.held && v.age < oldestAge {
			oldestAge = v.age
			targetID = v.noteID
		}
	}
	if targetID == 0 {
		return
	}
	sustained := s.channels[ch].sustain
	for i := range s.voices {
		v := &s.voices[i]
		if v.active && int(v.channel) == ch && v.key == key && v.held && v.noteID == targetID {
			v.held = false
			if sustained {
				v.sustained = true
			} else {
				s.enterRelease(v)
			}
		}
	}
}

// RenderPcm synthesizes up to len(outLR)/2 stereo interleaved 48 kHz frames.
// Zero-allocation when frameCount <= DefaultMaxPcmFrames.
func (s *SynthSink) RenderPcm(outLR []int16) int {
	frameCount := len(outLR) / 2
	if s == nil || s.sf == nil || frameCount <= 0 {
		return 0
	}
	outSamples := frameCount * 2
	anyActive := false
	for i := range s.voices {
		if s.voices[i].active {
			anyActive = true
			break
		}
	}
	if !anyActive {
		clear(outLR[:outSamples])
		return frameCount
	}

	var mix []float32
	if outSamples <= len(s.mixBuf) {
		mix = s.mixBuf[:outSamples]
	} else {
		if cap(s.dynMix) < outSamples {
			s.dynMix = make([]float32, outSamples)
		}
		mix = s.dynMix[:outSamples]
	}
	clear(mix)

	samples := s.sf.samples
	const invInt16 = float32(1.0 / 32768.0)

	for offset := 0; offset < frameCount; offset += synthSubBlock {
		block := synthSubBlock
		if offset+block > frameCount {
			block = frameCount - offset
		}
		for vi := range s.voices {
			v := &s.voices[vi]
			if !v.active {
				continue
			}
			envStart := v.envLevel
			s.stepEnvelope(v, block)
			if envStart <= 0 && v.envLevel <= 0 && v.active {
				continue
			}
			c := &s.channels[v.channel]
			gainEnd := v.noteGain * c.volume * c.expression * s.masterGain * v.envLevel
			gainStart := v.noteGain * c.volume * c.expression * s.masterGain * envStart
			gainStep := (gainEnd - gainStart) / float32(block)

			// Combine channel pan (0..1 -> -500..+500) and zone pan (-500..+500).
			pan := (c.pan-0.5)*2.0 + v.zone.pan/500.0
			if pan < -1.0 {
				pan = -1.0
			} else if pan > 1.0 {
				pan = 1.0
			}
			// Equal-power pan approximation.
			ang := (pan + 1.0) * 0.25 * math.Pi
			panL := float32(math.Cos(float64(ang)))
			panR := float32(math.Sin(float64(ang)))

			loopActive := v.zone.loopMode == 1 || (v.zone.loopMode == 3 && v.env != envRelease)
			endF := float64(v.zone.end)
			loopStartF := float64(v.zone.loopStart)
			loopEndF := float64(v.zone.loopEnd)
			loopLen := loopEndF - loopStartF

			pos := v.pos
			step := v.phaseStep
			g := gainStart
			mixIdx := offset * 2

			for i := 0; i < block; i++ {
				if loopActive && loopLen > 0 && pos >= loopEndF {
					pos -= loopLen
					if pos >= loopEndF {
						pos = loopStartF + math.Mod(pos-loopStartF, loopLen)
					}
				}
				if pos >= endF {
					v.active = false
					break
				}
				idx := int(pos)
				frac := float32(pos - float64(idx))
				s0 := float32(samples[idx])
				var s1 float32
				if loopActive && loopLen > 0 && idx+1 >= int(v.zone.loopEnd) {
					s1 = float32(samples[int(v.zone.loopStart)])
				} else if idx+1 < int(v.zone.end) {
					s1 = float32(samples[idx+1])
				}
				val := (s0 + (s1-s0)*frac) * invInt16
				if v.filterOn {
					out := v.b0*val + v.b1*v.x1 + v.b2*v.x2 - v.a1*v.y1 - v.a2*v.y2
					v.x2, v.x1 = v.x1, val
					v.y2, v.y1 = v.y1, out
					val = out
				}
				val *= g
				mix[mixIdx] += val * panL
				mix[mixIdx+1] += val * panR
				mixIdx += 2
				pos += step
				g += gainStep
			}
			v.pos = pos
		}
	}

	for i := 0; i < outSamples; i++ {
		f := mix[i] * 32767.0
		if f > 32767.0 {
			f = 32767.0
		} else if f < -32768.0 {
			f = -32768.0
		}
		outLR[i] = int16(f)
	}
	return frameCount
}
