// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"strings"
	"testing"
)

func TestSMBShellCommandsAndRedaction(t *testing.T) {
	var st SMBStatus
	var lastReq SMBMountRequest
	var cleared bool

	s := NewSession(Config{
		Tools: Tools{
			SMB: &SMBOps{
				Status: func(context.Context) (SMBStatus, error) {
					return st, nil
				},
				Mount: func(_ context.Context, req SMBMountRequest) (SMBStatus, error) {
					lastReq = req
					st = SMBStatus{
						Mounted:     true,
						MountPath:   "/smb0",
						Share:       req.Share,
						Username:    req.Username,
						Domain:      req.Domain,
						HasPassword: req.Password != "",
						ReadOnly:    req.ReadOnly,
					}
					if req.Save {
						st.Saved = &SMBSavedConfig{
							Share:       req.Share,
							Username:    req.Username,
							Domain:      req.Domain,
							HasPassword: req.Password != "",
							ReadOnly:    req.ReadOnly,
							AutoMount:   req.AutoMount,
						}
					}
					return st, nil
				},
				Unmount: func(context.Context) error {
					st.Mounted = false
					st.Share = ""
					return nil
				},
				Save: func(_ context.Context, req SMBMountRequest) (SMBSavedConfig, error) {
					lastReq = req
					saved := SMBSavedConfig{
						Share:       req.Share,
						Username:    req.Username,
						Domain:      req.Domain,
						HasPassword: req.Password != "",
						ReadOnly:    req.ReadOnly,
						AutoMount:   req.AutoMount,
					}
					st.Saved = &saved
					return saved, nil
				},
				Clear: func(context.Context) error {
					cleared = true
					st.Saved = nil
					return nil
				},
			},
		},
	})

	rc, out, errOut := execCmd(s, "smb status", "")
	if rc != 0 || !strings.Contains(out, "Mounted:     false") || errOut != "" {
		t.Fatalf("smb status: rc=%d out=%q err=%q", rc, out, errOut)
	}

	rc, out, errOut = execCmd(s, "smb mount --ro --auto //nas/roms player s3cr3t WORKGROUP", "")
	if rc != 0 || !strings.Contains(out, "mounted //nas/roms at /smb0 (ro)") || !strings.Contains(out, "saved to FES/SMB.JSON") {
		t.Fatalf("smb mount: rc=%d out=%q err=%q", rc, out, errOut)
	}
	if !lastReq.ReadOnly || !lastReq.AutoMount || !lastReq.Save || lastReq.Domain != "WORKGROUP" {
		t.Fatalf("unexpected mount req: %+v", lastReq)
	}

	rc, out, errOut = execCmd(s, "smb status", "")
	if rc != 0 || !strings.Contains(out, "Password:    (set)") || strings.Contains(out, "s3cr3t") {
		t.Fatalf("smb status leaked password or missing (set): rc=%d out=%q err=%q", rc, out, errOut)
	}

	rc, out, errOut = execCmd(s, "smb unmount", "")
	if rc != 0 || !strings.Contains(out, "unmounted /smb0") {
		t.Fatalf("smb unmount: rc=%d out=%q err=%q", rc, out, errOut)
	}

	rc, out, errOut = execCmd(s, "smb save --ro //nas/backup guest", "")
	if rc != 0 || !strings.Contains(out, "saved //nas/backup to FES/SMB.JSON") {
		t.Fatalf("smb save: rc=%d out=%q err=%q", rc, out, errOut)
	}

	rc, out, errOut = execCmd(s, "smb clear", "")
	if rc != 0 || !cleared || !strings.Contains(out, "cleared FES/SMB.JSON") {
		t.Fatalf("smb clear: rc=%d out=%q err=%q cleared=%t", rc, out, errOut, cleared)
	}

	if rc, _, _ := execCmd(s, "smb bogus", ""); rc == 0 {
		t.Fatal("expected nonzero exit for unknown subcommand")
	}
	if rc, _, _ := execCmd(s, "smb mount --unknown //nas/roms", ""); rc == 0 {
		t.Fatal("expected nonzero exit for unknown flag")
	}
}
