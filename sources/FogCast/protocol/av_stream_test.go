package protocol

import "testing"

func TestAVStreamOptionsNormalizeAndValidate(t *testing.T) {
	def := (AVStreamOptions{}).Normalize()
	if def.Source != DisplayFrameSourceAuto || def.Format != AVStreamFormatMKV || def.FPS != DefaultAVStreamFPS || def.Quality != DefaultAVStreamJPEGQuality {
		t.Fatalf("unexpected defaults: %+v", def)
	}
	if err := def.Validate(); err != nil {
		t.Fatalf("default validate failed: %v", err)
	}

	alias := (AVStreamOptions{Source: DisplayFrameSourceRaw, Format: "Matroska", FPS: 30, Quality: 90}).Normalize()
	if alias.Format != AVStreamFormatMKV {
		t.Fatalf("matroska alias normalized to %q, want %q", alias.Format, AVStreamFormatMKV)
	}
	if err := alias.Validate(); err != nil {
		t.Fatalf("alias validate failed: %v", err)
	}

	for _, tc := range []struct {
		name string
		opts AVStreamOptions
	}{
		{"bad source", AVStreamOptions{Source: "menu", Format: AVStreamFormatMKV, FPS: 15, Quality: 75}},
		{"bad format", AVStreamOptions{Source: DisplayFrameSourceAuto, Format: "mp4", FPS: 15, Quality: 75}},
		{"zero fps", AVStreamOptions{Source: DisplayFrameSourceAuto, Format: AVStreamFormatMKV, FPS: 0, Quality: 75}},
		{"high fps", AVStreamOptions{Source: DisplayFrameSourceAuto, Format: AVStreamFormatMKV, FPS: MaxDisplayStreamFPS + 1, Quality: 75}},
		{"low quality", AVStreamOptions{Source: DisplayFrameSourceAuto, Format: AVStreamFormatMKV, FPS: 15, Quality: -1}},
		{"high quality", AVStreamOptions{Source: DisplayFrameSourceAuto, Format: AVStreamFormatMKV, FPS: 15, Quality: 101}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.opts.Validate(); err == nil {
				t.Fatalf("expected validation error for %+v", tc.opts)
			}
		})
	}
}
