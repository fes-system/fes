package hostapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
)

type fakeBIOSFolders struct {
	chosen []string
	used   []string
	offers bool
}

func (f *fakeBIOSFolders) ListBIOSFolders(_ context.Context, offers bool) (fogcast.BIOSFolders, error) {
	out := fogcast.BIOSFolders{Folders: []fogcast.BIOSFolder{}, Offers: []fogcast.BIOSShareOffer{}}
	for _, path := range f.chosen {
		out.Folders = append(out.Folders, fogcast.BIOSFolder{Path: path, Chosen: true, State: "reading"})
	}
	f.offers = offers
	if offers {
		out.Offers = append(out.Offers, fogcast.BIOSShareOffer{From: "abc", Server: "nas", Share: "BIOS"})
	}
	return out, nil
}

func (f *fakeBIOSFolders) ChooseBIOSFolder(path string) error {
	if path == "" {
		return fogcast.ErrGamesPlace
	}
	f.chosen = append(f.chosen, path)
	return nil
}

func (f *fakeBIOSFolders) ForgetBIOSFolder(path string) error {
	if !slices.Contains(f.chosen, path) {
		return fogcast.ErrUnknownBIOSFolder
	}
	f.chosen = slices.DeleteFunc(f.chosen, func(have string) bool { return have == path })
	return nil
}

func (f *fakeBIOSFolders) UseBIOSShare(_ context.Context, from, share string) (sharemount.Status, error) {
	if from != "abc" {
		return sharemount.Status{}, sharemount.ErrUnknownShare
	}
	f.used = append(f.used, share)
	return sharemount.Status{ID: "def", Server: "nas", Name: share, Path: "/run/fogcast/shares/def", Mounted: true}, nil
}

func TestBIOSFolderRoutes(t *testing.T) {
	ctx := context.Background()
	fake := &fakeBIOSFolders{}
	mux := http.NewServeMux()
	registerBIOSFolders(mux, fake)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client := hostclient.NewClient(server.URL, server.Client())

	list, err := client.ChooseBIOSFolder(ctx, "/run/fogcast/shares/abc/Firmware")
	if err != nil || len(list.Folders) != 1 || !list.Folders[0].Chosen || list.Folders[0].State != "reading" || fake.offers {
		t.Fatalf("choose %+v %v", list, err)
	}
	if list, err = client.SharedBIOSFolders(ctx, true); err != nil || len(list.Offers) != 1 || list.Offers[0].Share != "BIOS" {
		t.Fatalf("list %+v %v", list, err)
	}
	share, err := client.UseBIOSShare(ctx, "abc", "BIOS")
	if err != nil || !share.Mounted || share.Share != "BIOS" || !slices.Equal(fake.used, []string{"BIOS"}) {
		t.Fatalf("use %+v %v", share, err)
	}
	var status *hostclient.HTTPStatusError
	if _, err := client.UseBIOSShare(ctx, "zzz", "BIOS"); !errors.As(err, &status) || status.StatusCode != http.StatusNotFound {
		t.Fatalf("use from an unknown share %v", err)
	}
	if list, err = client.ForgetBIOSFolder(ctx, "/run/fogcast/shares/abc/Firmware"); err != nil || len(list.Folders) != 0 {
		t.Fatalf("forget %+v %v", list, err)
	}
	if _, err := client.ForgetBIOSFolder(ctx, "/nowhere"); !errors.As(err, &status) || status.StatusCode != http.StatusNotFound {
		t.Fatalf("forget an unknown folder %v", err)
	}
}
