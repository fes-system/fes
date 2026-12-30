package fogcast

import (
	"context"
	"errors"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/sharemount"
)

// A kit host remembers network shares on FESDATA3, which keeps file
// permissions (the password stays readable by root only), and serves each
// under /run/fogcast/shares/<id> while it is mounted. These are kit facts,
// not config keys: an older host must still read a config this one wrote.
const kitNetworkShareStateDir = "/run/fogcast/fesdata3/network-shares"

// ErrNetworkSharesUnavailable means this host does not mount shares: it is
// not a kit host. A desktop mounts shares itself.
var ErrNetworkSharesUnavailable = errors.New("this host does not open network shares")

// NetworkShares is GET /api/v1/library/network-shares: whether this kit can
// mount shares at all, and the shares it remembers.
type NetworkShares struct {
	Supported bool                `json:"supported"`
	Shares    []sharemount.Status `json:"shares"`
}

func (s *Service) openNetworkShares(ctx context.Context) error {
	manager, err := sharemount.OpenManager(kitNetworkShareStateDir, catalog.NetworkShareMountDir)
	if err != nil {
		return err
	}
	// A share that comes back after a restart or an outage has games the
	// start-up scan could not see.
	manager.OnMount = func() { _, _ = s.StartLibraryScan(context.Background()) }
	s.networkShares = manager
	manager.Start(ctx)
	s.startFavoriteCopies(kitFavoriteCopiesDir)
	return nil
}

// ListNetworkShares returns the remembered shares.
func (s *Service) ListNetworkShares() (NetworkShares, error) {
	if s.networkShares == nil {
		return NetworkShares{}, ErrNetworkSharesUnavailable
	}
	return NetworkShares{Supported: s.networkShares.Supported(), Shares: s.networkShares.List()}, nil
}

// AddNetworkShare mounts a share and remembers it once that worked. Its
// folder can then be sorted and added like any other games folder.
func (s *Service) AddNetworkShare(ctx context.Context, share sharemount.Share) (sharemount.Status, error) {
	if s.networkShares == nil {
		return sharemount.Status{}, ErrNetworkSharesUnavailable
	}
	return s.networkShares.Add(ctx, share)
}

// RemoveNetworkShare unmounts and forgets a share. Games folders inside it
// stay and show as offline until they are removed too.
func (s *Service) RemoveNetworkShare(id string) error {
	if s.networkShares == nil {
		return ErrNetworkSharesUnavailable
	}
	return s.networkShares.Remove(id)
}
