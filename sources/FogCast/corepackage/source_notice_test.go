package corepackage

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

func portSource() *Source {
	return &Source{
		License:            "(BSD-3-Clause AND GPL-3.0-or-later) AND GPL-3.0-or-later",
		Repository:         "https://github.com/fes-system/NES_MiSTer",
		Revision:           strings.Repeat("a", 40),
		UpstreamRepository: "https://github.com/MiSTer-devel/NES_MiSTer",
		UpstreamRevision:   strings.Repeat("b", 40),
		Notice:             "Copyright (c) 2001-2002 Daniel Wallner\n\tRedistributions in synthesized form must reproduce the above copyright notice.",
	}
}

func TestSourceNoticeRoundTripsThroughAnArchive(t *testing.T) {
	payload := bytes.Repeat([]byte{1, 2, 3, 4}, 256)
	desc := sampleFormat2Descriptor(payload)
	plain, plainIns, err := BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	desc.Source = portSource()
	archive, ins, err := BuildFormat2Archive(desc, payload)
	if err != nil {
		t.Fatal(err)
	}
	if ins.PackageID == plainIns.PackageID || bytes.Equal(archive, plain) {
		t.Fatal("the source notice is not part of the package identity")
	}
	staged, err := StageBytes(context.Background(), t.TempDir(), archive)
	if err != nil {
		t.Fatal(err)
	}
	defer staged.Cleanup()
	if got := staged.Descriptor.Source; got == nil || *got != *desc.Source {
		t.Fatalf("source = %+v", got)
	}
	clone := ins.Clone()
	clone.Descriptor.Source.Notice = "changed"
	if ins.Descriptor.Source.Notice == "changed" {
		t.Fatal("Clone shares the source notice")
	}
	if plainIns.Descriptor.Source != nil {
		t.Fatal("a package without a source notice decoded one")
	}
}

func TestSourceNoticeValidation(t *testing.T) {
	payload := bytes.Repeat([]byte{1, 2, 3, 4}, 256)
	for name, mutate := range map[string]func(*Source){
		"no licence":         func(s *Source) { s.License = "" },
		"http repository":    func(s *Source) { s.Repository = "http://github.com/fes-system/NES_MiSTer" },
		"short revision":     func(s *Source) { s.Revision = "abc" },
		"upstream alone":     func(s *Source) { s.UpstreamRevision = "" },
		"empty notice":       func(s *Source) { s.Notice = "" },
		"huge notice":        func(s *Source) { s.Notice = strings.Repeat("x", MaxSourceNotice+1) },
		"escapes past limit": func(s *Source) { s.Notice = strings.Repeat("\\", MaxSourceNotice/2+1) },
		"control in notice":  func(s *Source) { s.Notice = "bell\a" },
		"control in licence": func(s *Source) { s.License = "GPL\n" },
	} {
		desc := sampleFormat2Descriptor(payload)
		desc.Source = portSource()
		mutate(desc.Source)
		if _, _, err := BuildFormat2Archive(desc, payload); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestManifestSourceTableIsClosed(t *testing.T) {
	payload := bytes.Repeat([]byte{1, 2, 3, 4}, 256)
	desc := sampleFormat2Descriptor(payload)
	desc.Source = portSource()
	manifest, err := EncodeFormat2Manifest(desc)
	if err != nil {
		t.Fatal(err)
	}
	extra := bytes.Replace(manifest, []byte("\n[source]\n"), []byte("\n[source]\nbranch = \"fes\"\n"), 1)
	if _, err := decode(extra, payload); err == nil {
		t.Fatalf("unknown source field: %v", err)
	}
	missing := bytes.Replace(manifest, []byte("notice = "), []byte("notes = "), 1)
	if _, err := decode(missing, payload); err == nil {
		t.Fatal("source without notice accepted")
	}
}

// The notice limit counts JSON escapes, so the kit's descriptor echo fits one
// protocol response however the notice is written.
func TestSourceNoticeLimitCountsEscapes(t *testing.T) {
	payload := bytes.Repeat([]byte{1, 2, 3, 4}, 256)
	for _, notice := range []string{
		strings.Repeat("x", MaxSourceNotice),
		strings.Repeat("\\", MaxSourceNotice/2),
		strings.Repeat("\"\n", MaxSourceNotice/4),
	} {
		desc := sampleFormat2Descriptor(payload)
		desc.Source = portSource()
		desc.Source.Notice = notice
		if _, _, err := BuildFormat2Archive(desc, payload); err != nil {
			t.Errorf("notice of %d bytes (%d escaped) refused: %v", len(notice), escapedNoticeSize(notice), err)
		}
	}
}
