//go:build !tamago

// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

// DefaultMaxSynthSampleBytes bounds the parsed SF2 16-bit PCM sample pool on
// non-tamago hosts (matching protocol.SoundFontMaxBytes).
const DefaultMaxSynthSampleBytes int64 = 192 << 20
