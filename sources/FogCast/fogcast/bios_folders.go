package fogcast

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
	"github.com/fes-system/fes/sources/software/smbdiscover"
	"github.com/fes-system/fes/sources/software/systems"
)

// BIOSFolders is what FES reads BIOS files from, for the places a player
// picks a BIOS folder: setup's games step and Settings › Firmware.
type BIOSFolders struct {
	Folders []BIOSFolder `json:"folders"`
	// Offers are the other shares of the servers of the shares FES has open:
	// one named BIOS, or one whose top may hold a BIOS folder. Deano's NAS
	// shares Games and, above it, EmuHD with EmuHD/BIOS.
	Offers []BIOSShareOffer `json:"offers"`
}

// BIOSFolder is one shared BIOS folder.
type BIOSFolder struct {
	Path string `json:"path"`
	// Chosen says the player picked it; otherwise FES found it by itself.
	Chosen bool `json:"chosen,omitempty"`
	// State is "read", "reading" while its share is being read, or
	// "offline" when it can't be read now.
	State string `json:"state"`
}

// BIOSShareOffer is a share that FES can open with the account of the share
// From, one of those it has open. Look says the share isn't named BIOS: FES
// opens it only if a folder named BIOS is at its top.
type BIOSShareOffer struct {
	From   string `json:"from"`
	Server string `json:"server"`
	Share  string `json:"share"`
	Look   bool   `json:"look,omitempty"`
}

// ErrNoBIOSFolderInShare says a share had no folder named BIOS at its top.
var ErrNoBIOSFolderInShare = errors.New("that share has no folder named BIOS at its top")

// shareNames lists a server's shares; smbdiscover's, swapped in tests.
var shareNames = smbdiscover.Shares

// ListBIOSFolders says which shared BIOS folders FES reads. With offers it
// also asks the servers of the open shares for a share named BIOS, which
// takes a moment a server.
func (s *Service) ListBIOSFolders(ctx context.Context, offers bool) (BIOSFolders, error) {
	if s.gamesPlaces == nil {
		return BIOSFolders{}, ErrNoGamesPlaces
	}
	out := BIOSFolders{Folders: []BIOSFolder{}, Offers: []BIOSShareOffer{}}
	near, far := s.biosPlaces()
	read := near.read(false).shared
	c := &s.shareBIOSFolders
	c.mu.Lock()
	farKnown := c.key == far.key() && !c.at.IsZero()
	farOld := farKnown && time.Since(c.at) >= sharedBIOSMaxAge
	if farKnown {
		read = append(read, c.index.shared...)
	}
	farReading := c.reading != nil
	c.mu.Unlock()
	if (!farKnown || farOld) && !far.empty() {
		// Start the read, or read an old listing again so a BIOS folder made
		// or taken away since shows: the folders say "reading" meanwhile.
		s.shareBIOS(far, false)
		farReading = true
	}
	chosen := s.gamesPlaces.chosenBIOS()
	add := func(path string, isChosen bool) {
		if slices.ContainsFunc(out.Folders, func(f BIOSFolder) bool { return f.Path == path }) {
			return
		}
		state := "offline"
		switch {
		case slices.Contains(read, path):
			state = "read"
		case catalog.OnNetworkShare(path) && farReading && s.shareMounted(path):
			state = "reading"
		}
		out.Folders = append(out.Folders, BIOSFolder{Path: path, Chosen: isChosen, State: state})
	}
	for _, path := range chosen {
		add(path, true)
	}
	for _, path := range read {
		add(path, false)
	}
	for _, path := range append(slices.Clone(near.files), far.files...) {
		add(path, false)
	}
	if offers {
		out.Offers = s.biosShareOffers(ctx)
	}
	return out, nil
}

// shareMounted says whether path is inside a share FES has open now.
func (s *Service) shareMounted(path string) bool {
	if s.networkShares == nil {
		return false
	}
	for _, share := range s.networkShares.List() {
		if share.Mounted && insideFolder(share.Path, path) {
			return true
		}
	}
	return false
}

func (s *Service) biosShareOffers(ctx context.Context) []BIOSShareOffer {
	out := []BIOSShareOffer{}
	if s.networkShares == nil {
		return out
	}
	shares := s.networkShares.List()
	asked := map[string]bool{}
	for _, share := range shares {
		server := strings.ToLower(share.Server)
		if !share.Mounted || asked[server] {
			continue
		}
		account, ok := s.networkShares.Account(share.ID)
		if !ok {
			continue
		}
		asked[server] = true
		names, err := shareNames(ctx, account.Server, account.Username, account.Password, account.Domain)
		if err != nil {
			continue
		}
		var look []BIOSShareOffer
		for _, name := range names {
			id := sharemount.ShareID(share.Server, name)
			// A share FES remembers is the player's already.
			if slices.ContainsFunc(shares, func(have sharemount.Status) bool { return have.ID == id }) {
				continue
			}
			offer := BIOSShareOffer{From: share.ID, Server: share.Server, Share: name}
			if systems.IsBIOSFolderName(name) {
				out = append(out, offer)
			} else {
				offer.Look = true
				look = append(look, offer)
			}
		}
		out = append(out, look...)
	}
	return out
}

// ChooseBIOSFolder keeps a folder the player picked as a BIOS folder. FES
// reads it at once.
func (s *Service) ChooseBIOSFolder(path string) error {
	if s.gamesPlaces == nil {
		return ErrNoGamesPlaces
	}
	clean := filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(clean) || clean == filepath.Dir(clean) {
		return ErrGamesPlace
	}
	if info, err := os.Stat(clean); err != nil || !info.IsDir() {
		return ErrGamesPlace
	}
	return s.gamesPlaces.chooseBIOS(clean)
}

// ForgetBIOSFolder drops a BIOS folder the player picked.
func (s *Service) ForgetBIOSFolder(path string) error {
	if s.gamesPlaces == nil {
		return ErrNoGamesPlaces
	}
	return s.gamesPlaces.forgetBIOS(filepath.Clean(strings.TrimSpace(path)))
}

// UseBIOSShare opens a server's share named BIOS with the account of the
// share from, one FES has open on that server. An open share named BIOS is
// read as a shared BIOS folder.
func (s *Service) UseBIOSShare(ctx context.Context, from, name string) (sharemount.Status, error) {
	if s.networkShares == nil {
		return sharemount.Status{}, ErrNetworkSharesUnavailable
	}
	account, ok := s.networkShares.Account(from)
	if !ok {
		return sharemount.Status{}, sharemount.ErrUnknownShare
	}
	id := sharemount.ShareID(account.Server, name)
	remembered := slices.ContainsFunc(s.networkShares.List(), func(have sharemount.Status) bool { return have.ID == id })
	account.Name = name
	status, err := s.networkShares.Add(ctx, account)
	if err != nil || systems.IsBIOSFolderName(name) {
		return status, err
	}
	// Another share: FES reads a BIOS folder at its top by itself. Without
	// one, a share FES opened only to look goes again.
	entries, err := os.ReadDir(status.Path)
	if err == nil && slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.IsDir() && systems.IsBIOSFolderName(e.Name()) }) {
		return status, nil
	}
	if !remembered {
		_ = s.networkShares.Remove(status.ID)
	}
	return sharemount.Status{}, ErrNoBIOSFolderInShare
}
