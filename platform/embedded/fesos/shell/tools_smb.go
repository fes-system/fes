// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"fmt"
	"io"
	"strings"
)

func (s *Session) cmdSMB(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	ops := s.cfg.Tools.SMB
	if ops == nil || ops.Status == nil {
		fmt.Fprintln(stderr, "smb: SMB client unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: smb status")
			return 1
		}
		st, err := ops.Status(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "smb status: %v\n", err)
			return 1
		}
		printSMBStatus(stdout, st)
		return 0
	case "mount":
		if ops.Mount == nil {
			fmt.Fprintln(stderr, "smb mount: unavailable")
			return 1
		}
		req, err := parseSMBMountArgs(args[1:], true)
		if err != nil {
			fmt.Fprintf(stderr, "smb mount: %v\n", err)
			fmt.Fprintln(stderr, "usage: smb mount [--ro] [--save] [--auto] [<//server[:port]/share> [user [password [domain]]]]")
			return 1
		}
		st, err := ops.Mount(ctx, req)
		if err != nil {
			fmt.Fprintf(stderr, "smb mount: %v\n", err)
			return 1
		}
		mode := "rw"
		if st.ReadOnly {
			mode = "ro"
		}
		mountPath := st.MountPath
		if mountPath == "" {
			mountPath = "/smb0"
		}
		fmt.Fprintf(stdout, "mounted %s at %s (%s)\n", st.Share, mountPath, mode)
		if req.Save {
			fmt.Fprintln(stdout, "saved to FES/SMB.JSON")
		}
		return 0
	case "unmount", "umount":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: smb unmount")
			return 1
		}
		if ops.Unmount == nil {
			fmt.Fprintln(stderr, "smb unmount: unavailable")
			return 1
		}
		if err := ops.Unmount(ctx); err != nil {
			fmt.Fprintf(stderr, "smb unmount: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "unmounted /smb0")
		return 0
	case "save":
		if ops.Save == nil {
			fmt.Fprintln(stderr, "smb save: unavailable")
			return 1
		}
		req, err := parseSMBMountArgs(args[1:], false)
		if err != nil {
			fmt.Fprintf(stderr, "smb save: %v\n", err)
			fmt.Fprintln(stderr, "usage: smb save [--ro] [--auto] <//server[:port]/share> [user [password [domain]]]")
			return 1
		}
		saved, err := ops.Save(ctx, req)
		if err != nil {
			fmt.Fprintf(stderr, "smb save: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "saved %s to FES/SMB.JSON (auto_mount=%t, read_only=%t)\n", saved.Share, saved.AutoMount, saved.ReadOnly)
		return 0
	case "clear":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: smb clear")
			return 1
		}
		if ops.Clear == nil {
			fmt.Fprintln(stderr, "smb clear: unavailable")
			return 1
		}
		if err := ops.Clear(ctx); err != nil {
			fmt.Fprintf(stderr, "smb clear: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "cleared FES/SMB.JSON")
		return 0
	default:
		fmt.Fprintln(stderr, "usage: smb [status|mount|unmount|save|clear]")
		return 1
	}
}

func parseSMBMountArgs(args []string, allowEmptyShare bool) (SMBMountRequest, error) {
	var req SMBMountRequest
	var pos []string
	for _, a := range args {
		switch a {
		case "--ro", "-r":
			req.ReadOnly = true
		case "--save":
			req.Save = true
		case "--auto":
			req.AutoMount = true
			if allowEmptyShare {
				req.Save = true
			}
		default:
			if strings.HasPrefix(a, "-") && len(pos) == 0 {
				return SMBMountRequest{}, fmt.Errorf("unknown flag %q", a)
			}
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 {
		if !allowEmptyShare {
			return SMBMountRequest{}, fmt.Errorf("share URL is required")
		}
		return req, nil
	}
	if len(pos) > 4 {
		return SMBMountRequest{}, fmt.Errorf("too many arguments")
	}
	req.Share = pos[0]
	if len(pos) >= 2 {
		req.Username = pos[1]
	}
	if len(pos) >= 3 {
		req.Password = pos[2]
	}
	if len(pos) >= 4 {
		req.Domain = pos[3]
	}
	return req, nil
}

func printSMBStatus(w io.Writer, st SMBStatus) {
	fmt.Fprintf(w, "Mounted:     %t\n", st.Mounted)
	if st.Mounted {
		mountPath := st.MountPath
		if mountPath == "" {
			mountPath = "/smb0"
		}
		mode := "rw"
		if st.ReadOnly {
			mode = "ro"
		}
		user := st.Username
		if user == "" {
			user = "guest"
		}
		pw := "(none)"
		if st.HasPassword {
			pw = "(set)"
		}
		fmt.Fprintf(w, "Path:        %s\n", mountPath)
		fmt.Fprintf(w, "Share:       %s\n", st.Share)
		fmt.Fprintf(w, "Mode:        %s\n", mode)
		fmt.Fprintf(w, "Username:    %s\n", user)
		if st.Domain != "" {
			fmt.Fprintf(w, "Domain:      %s\n", st.Domain)
		}
		fmt.Fprintf(w, "Password:    %s\n", pw)
	}
	if st.LastError != "" {
		fmt.Fprintf(w, "Last Error:  %s\n", st.LastError)
	}
	if st.Saved != nil {
		user := st.Saved.Username
		if user == "" {
			user = "guest"
		}
		pw := "(none)"
		if st.Saved.HasPassword {
			pw = "(set)"
		}
		fmt.Fprintf(w, "Saved:       %s (user=%s pw=%s ro=%t auto=%t)\n",
			st.Saved.Share, user, pw, st.Saved.ReadOnly, st.Saved.AutoMount)
	} else {
		fmt.Fprintln(w, "Saved:       (none)")
	}
}
