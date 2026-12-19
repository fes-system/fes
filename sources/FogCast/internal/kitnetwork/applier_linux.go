//go:build linux

package kitnetwork

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
)

// Port is the kit image's wired port and how its DHCP client runs
// (image/buildroot/.../init.d/S20mister-network).
type Port struct {
	Interface  string // eth0
	PIDFile    string // the DHCP client's pid file, /run/udhcpc.pid
	InitScript string // starts the DHCP client, /etc/init.d/S20mister-network
	ResolvConf string // /etc/resolv.conf, a link into tmpfs on the kit
	IP         string // /usr/sbin/ip
}

// KitPort is the kit image's eth0.
var KitPort = Port{
	Interface:  "eth0",
	PIDFile:    "/run/udhcpc.pid",
	InitScript: "/etc/init.d/S20mister-network",
	ResolvConf: "/etc/resolv.conf",
	IP:         "/usr/sbin/ip",
}

// ApplyStatic stops the DHCP client and puts s on the port: the address,
// the default route and the name servers.
func (p Port) ApplyStatic(ctx context.Context, s Static) error {
	if err := p.stopDHCP(ctx); err != nil {
		return err
	}
	network := s.Prefix.Masked()
	steps := [][]string{
		{"-4", "addr", "flush", "dev", p.Interface},
		{"link", "set", p.Interface, "up"},
		{"addr", "add", s.Prefix.String(), "brd", broadcast(network).String(), "dev", p.Interface},
		{"route", "replace", "default", "via", s.Gateway.String(), "dev", p.Interface},
	}
	for _, args := range steps {
		if err := p.run(ctx, p.IP, args...); err != nil {
			return err
		}
	}
	var b strings.Builder
	for _, dns := range s.DNS {
		fmt.Fprintf(&b, "nameserver %s # %s\n", dns, p.Interface)
	}
	return p.writeResolv(b.String())
}

// ApplyDHCP hands the port back to the image's DHCP client. A client that
// already runs is left alone.
func (p Port) ApplyDHCP(ctx context.Context) error {
	if _, ok := p.dhcpPID(); ok {
		return nil
	}
	if err := p.run(ctx, p.IP, "-4", "addr", "flush", "dev", p.Interface); err != nil {
		return err
	}
	_ = p.writeResolv("")
	// The script backgrounds the client; a new session keeps it out of the
	// kit software's process group, which is stopped on every update.
	cmd := exec.CommandContext(ctx, p.InitScript, "start")
	// Its output goes nowhere: a pipe would stay open in the client and
	// keep this call waiting. The client logs to syslog itself.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("start DHCP: %w", err)
	}
	return nil
}

// dhcpPID is the running DHCP client, checked by its pid file and name.
func (p Port) dhcpPID() (int, bool) {
	raw, err := os.ReadFile(p.PIDFile)
	if err != nil {
		return 0, false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 1 {
		return 0, false
	}
	comm, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm"))
	if err != nil || strings.TrimSpace(string(comm)) != "udhcpc" {
		return 0, false
	}
	return pid, true
}

func (p Port) stopDHCP(ctx context.Context) error {
	pid, ok := p.dhcpPID()
	if !ok {
		return nil
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("stop DHCP: %w", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("stop DHCP: the client did not exit")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	if err := os.Remove(p.PIDFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// writeResolv replaces this port's name server lines. The kit's
// resolv.conf is a link into tmpfs; a target elsewhere is left alone.
func (p Port) writeResolv(lines string) error {
	target, err := filepath.EvalSymlinks(p.ResolvConf)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		dest, lerr := os.Readlink(p.ResolvConf)
		if lerr != nil {
			return err
		}
		if !filepath.IsAbs(dest) {
			dest = filepath.Join(filepath.Dir(p.ResolvConf), dest)
		}
		target = filepath.Clean(dest)
	}
	if !strings.HasPrefix(target, "/tmp/") && !strings.HasPrefix(target, "/run/") {
		return fmt.Errorf("resolv.conf is %s, not on tmpfs", target)
	}
	old, _ := os.ReadFile(target)
	var keep strings.Builder
	tag := "# " + p.Interface
	for _, line := range strings.Split(string(old), "\n") {
		if line == "" || strings.HasSuffix(strings.TrimSpace(line), tag) {
			continue
		}
		keep.WriteString(line + "\n")
	}
	keep.WriteString(lines)
	return atomicwrite.WriteFile(target, []byte(keep.String()), 0o644)
}

func (p Port) run(ctx context.Context, name string, args ...string) error {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %v: %s", filepath.Base(name), strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
