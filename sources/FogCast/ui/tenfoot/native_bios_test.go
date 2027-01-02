// SPDX-License-Identifier: GPL-3.0-or-later

package tenfoot

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
)

type testCardBIOS struct {
	mu    sync.Mutex
	added string
}

func (c *testCardBIOS) BIOSFiles(context.Context) (hostclient.BIOSFiles, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	item := hostclient.BIOSFile{CoreID: protocol.MisterPsxCore, ROMID: "bios", System: "psx", Label: "BIOS", Auto: true, Sizes: []int64{512 << 10}}
	if c.added != "" {
		item.Files = []string{c.added}
	}
	return hostclient.BIOSFiles{Files: []hostclient.BIOSFile{item}}, nil
}

func (*testCardBIOS) BIOSDirectory(_ context.Context, dir string) ([]fs.DirEntry, error) {
	return fs.ReadDir(fstest.MapFS{"games/bad.bin": {}, "games/sample.bin": {}}, dir)
}

func (c *testCardBIOS) AddBIOSFromCard(_ context.Context, cores []string, src string) ([]string, error) {
	if !slices.Equal(cores, []string{protocol.MisterPsxCore}) || src != "games/sample.bin" {
		return nil, errors.New("wrong file")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.added = "sample.bin"
	return []string{c.added}, nil
}

func TestNativeBIOSPickerOffline(t *testing.T) {
	a := NewApp(nil, 1280, 720)
	a.nativeLocalOnly = true
	a.localInstalled = map[string]string{protocol.MisterPsxCore: "one"}
	a.SetNativeBIOSStore(&testCardBIOS{})
	press := func(cmd Command) { a.HandleCommand(cmd, time.Now()) }
	openFirmwareSection(t, a)
	focusSettingsRow(t, a, "system-bios-psx", time.Now())
	press(CmdSelect)
	waitSnapshot(t, a, func(s Snapshot) bool {
		return s.FirmwareCard.Content.AddFirst && strings.Contains(s.FirmwareCard.Content.Title, "needs your BIOS")
	})
	badge := func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		_, value, _ := a.settingsFirmwareSummaryLocked()
		return value
	}
	if got := badge(); got != "Add BIOS" {
		t.Fatalf("firmware badge without host = %q", got)
	}
	press(CmdSelect)
	at := func(name string) {
		t.Helper()
		waitFor(t, a, name, func(s Snapshot) bool {
			p := s.CoreLibrary
			return p.Open && !p.Busy && len(p.Rows) > p.Index && p.Rows[p.Index].Name == name
		})
	}
	at("SD card")
	if rows := a.Snapshot().CoreLibrary.Rows; len(rows) != 1 {
		t.Fatalf("expected just the SD card, got %+v", rows)
	}
	press(CmdSelect)
	at("games/")
	press(CmdBack)
	at("SD card")
	press(CmdBack)
	if s := a.Snapshot(); s.CoreLibrary.Open || !s.FirmwareCard.Open {
		t.Fatal("Back did not return to the BIOS card")
	}
	press(CmdSelect)
	press(CmdSelect)
	at("games/")
	press(CmdSelect)
	at("bad.bin")
	press(CmdSelect)
	waitSnapshot(t, a, func(s Snapshot) bool {
		return s.CoreLibrary.Open && !s.CoreLibrary.Busy && s.CoreLibrary.Status == "wrong file"
	})
	press(CmdDown)
	at("sample.bin")
	press(CmdSelect)
	waitSnapshot(t, a, func(s Snapshot) bool {
		return !s.CoreLibrary.Open && s.FirmwareCard.Content.Title == "The PlayStation BIOS is ready"
	})
	if got := badge(); got != "Ready" {
		t.Fatalf("firmware badge after a pick = %q", got)
	}
}

func TestNativeBIOSUnavailableCard(t *testing.T) {
	a := NewApp(nil, 1280, 720)
	a.nativeLocalOnly = true
	a.localInstalled = map[string]string{protocol.MisterPsxCore: "one"}
	a.openSystemBIOSCardLocked("psx")
	card := a.firmwareCard.Content
	if card.Secondary != "" || !strings.Contains(strings.Join(card.Body, " "), "writable") {
		t.Fatalf("missing instructions for a read-only card: %+v", card)
	}
	if _, badge, alert := a.settingsFirmwareSummaryLocked(); badge != "Card unavailable" || !alert {
		t.Fatalf("unavailable card tile = %s, alert %t", badge, alert)
	}
}

func TestNativeBIOSFoldersRowShownWithSameWording(t *testing.T) {
	a := NewApp(nil, 1280, 720)
	a.nativeLocalOnly = true
	a.localInstalled = map[string]string{protocol.MisterPsxCore: "one"}
	a.SetNativeBIOSStore(&testCardBIOS{})
	a.client = NewClient("http://127.0.0.1:0", nil)
	a.mu.Lock()
	if !a.hasBIOSFoldersLocked() {
		a.mu.Unlock()
		t.Fatal("expected BIOS folders row enabled with nativeBIOS and client")
	}
	rows := a.settingsFirmwareRowsLocked()
	a.mu.Unlock()
	if len(rows) == 0 || rows[0].ID != settingsBIOSFoldersRow || rows[0].Label != "BIOS folders" {
		t.Fatalf("expected first Firmware row to be BIOS folders, got %+v", rows)
	}
}
