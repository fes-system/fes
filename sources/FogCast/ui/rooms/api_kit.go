package rooms

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/fes-system/fes/sources/software/internal/localcores"
	lua "github.com/yuin/gopher-lua"
)

// localCoresWarmRetry is how often kit.cores asks again while the agent is
// still filling the catalog caches. The list call itself returns immediately.
const localCoresWarmRetry = 200 * time.Millisecond

const localCoresStartupRetry = 60 * time.Second

// LocalCores is the kit-local control socket. A nil value leaves the kit
// table unset. Tenfoot passes *localcores.Client only for -gfx menu-display.
// A host session leaves it nil.
type LocalCores interface {
	List(ctx context.Context) ([]localcores.Core, error)
}

// ErrNoLocalCores is returned when a core destination is activated and no
// client was injected. The room keeps running.
var ErrNoLocalCores = errors.New("local cores are not available")

var _ LocalCores = (*localcores.Client)(nil)

func (r *Instance) installKit() *lua.LTable {
	L := r.L
	t := L.NewTable()
	L.SetFuncs(t, map[string]lua.LGFunction{
		"cores": r.kitCores,
	})
	return t
}

// kit.cores([{core_ids = {...}},] function(rows, err) end) lists installed
// cores, or only those named. rows are
// {package_id, core_id, name, needs, launchable, cartridge, block, inputs}.
func (r *Instance) kitCores(L *lua.LState) int {
	var only map[string]bool
	cbArg := 1
	if opts, ok := L.Get(1).(*lua.LTable); ok {
		cbArg = 2
		if ids, ok := opts.RawGetString("core_ids").(*lua.LTable); ok {
			only = map[string]bool{}
			ids.ForEach(func(_, v lua.LValue) {
				if s, ok := v.(lua.LString); ok {
					only[string(s)] = true
				}
			})
		}
	}
	cb := L.CheckFunction(cbArg)
	client := r.opts.Local
	if client == nil {
		r.deliver(asyncResult{api: "kit.cores", cb: cb, err: ErrNoLocalCores})
		return 0
	}
	go func() {
		cores, err := listLocalCores(r.ctx, client, localCoresStartupRetry)
		if err != nil {
			r.deliver(asyncResult{api: "kit.cores", cb: cb, err: err})
			return
		}
		if only != nil {
			kept := make([]localcores.Core, 0, len(only))
			for _, c := range cores {
				if only[c.CoreID] {
					kept = append(kept, c)
				}
			}
			cores = kept
		}
		if cores == nil {
			cores = []localcores.Core{}
		}
		r.deliver(asyncResult{api: "kit.cores", cb: cb, cores: cores})
	}()
	return 0
}

// Listing is read-only. A socket that is not listening yet, or a timed-out
// catalog read, may recover during startup. Permanent errors stay visible;
// closing the room cancels both the read and the retry wait.
func listLocalCores(ctx context.Context, client LocalCores, budget time.Duration) ([]localcores.Core, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		requestCtx, requestCancel := context.WithTimeout(ctx, 3*time.Second)
		cores, err := client.List(requestCtx)
		requestCancel()
		var timeout net.Error
		transient := errors.Is(err, localcores.ErrUnavailable) || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout())
		if err == nil || (!errors.Is(err, localcores.ErrWarming) && !transient) {
			return cores, err
		}
		timer := time.NewTimer(localCoresWarmRetry)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func (r *Instance) coresTable(cores []localcores.Core) *lua.LTable {
	t := r.L.NewTable()
	for _, c := range cores {
		if !r.coreShown(c.CoreID) {
			continue
		}
		row := r.L.NewTable()
		row.RawSetString("package_id", lua.LString(c.PackageID))
		row.RawSetString("core_id", lua.LString(c.CoreID))
		row.RawSetString("name", lua.LString(r.coreName(c.CoreID, c.Name)))
		row.RawSetString("abi", lua.LString(c.ABI))
		row.RawSetString("needs", lua.LString(c.Needs))
		row.RawSetString("launchable", lua.LBool(c.Launchable))
		row.RawSetString("cartridge", lua.LBool(c.Cartridge))
		row.RawSetString("hard_disk", lua.LBool(c.HardDisk))
		if c.FirmwareSize > 0 {
			row.RawSetString("firmware_size", lua.LNumber(c.FirmwareSize))
		}
		row.RawSetString("block", lua.LString(c.Block))
		inputs := r.L.NewTable()
		for _, name := range c.Inputs {
			inputs.Append(lua.LString(name))
		}
		row.RawSetString("inputs", inputs)
		t.Append(row)
	}
	return t
}
