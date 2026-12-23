//go:build linux

package kitinit

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestServiceIsNotPartOfTheKitSoftware(t *testing.T) {
	t.Setenv("FES_SOFTWARE_MANAGED", "1")
	t.Setenv("FES_SOFTWARE_BUNDLE_ID", "bundle")
	t.Setenv("KEPT", "yes")
	dir := t.TempDir()
	script, pidFile, envFile := filepath.Join(dir, "service"), filepath.Join(dir, "pid"), filepath.Join(dir, "env")
	// The service stays behind after the script ends.
	body := "#!/bin/sh\n[ \"$1\" = restart ] || exit 1\nenv >" + envFile + "\nsleep 30 &\necho $! >" + pidFile + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), script, "restart"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	env, err := os.ReadFile(envFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(env), "FES_SOFTWARE_") || !strings.Contains(string(env), "KEPT=yes") {
		t.Fatal("the service has a FES_SOFTWARE_ variable, or lost another one")
	}
	group, err := syscall.Getpgid(pid)
	if err != nil || group == syscall.Getpgrp() {
		t.Fatalf("service process group %d, %v", group, err)
	}
}

func TestFailedScriptIsReported(t *testing.T) {
	if err := Run(context.Background(), "/bin/false"); err == nil {
		t.Fatal("a failed script was not reported")
	}
}
