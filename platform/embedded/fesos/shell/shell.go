// SPDX-License-Identifier: GPL-3.0-or-later

// Package shell provides a minimal, transport-independent command shell for
// bare-metal FesOS. It intentionally supports only single commands with basic
// quoting, filesystem inspection/transfer, and a small set of diagnostic tools
// (no pipes, subshells, globs, or scripting).
package shell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"io/fs"
	"path"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/serial"
)

// InfoRow is one key/value line emitted by status / diag.
type InfoRow struct {
	Key   string
	Value string
}

// NetworkStatus summarizes the active network interface for the net command.
type NetworkStatus struct {
	Address     string
	Gateway     string
	MAC         string
	DHCP        bool
	DHCPServer  string
	LeaseRemain time.Duration
	RXPackets   uint64
	TXPackets   uint64
	RXBytes     uint64
	TXBytes     uint64
	Extra       []InfoRow
}

// PackageSummary describes one installed core package for the packages command.
type PackageSummary struct {
	CoreID    string
	PackageID string
	Version   string
	Selected  bool
}

// BootStatus summarizes the dual-boot selector configuration for the boot command.
type BootStatus struct {
	Default     string
	Next        string
	Source      string
	TrialState  string
	BackupAvail bool
}

// BootOps holds optional dual-boot inspection and update callbacks.
type BootOps struct {
	Status    func(ctx context.Context) (BootStatus, error)
	Set       func(ctx context.Context, target string, persist bool) (BootStatus, error)
	ClearNext func(ctx context.Context) (BootStatus, error)
	Switch    func(ctx context.Context, target string, persist bool) error
	Rollback  func(ctx context.Context, rebootNow bool) (BootRollbackResult, error)
}

// NetConfigSummary describes the saved wired IPv4 configuration.
type NetConfigSummary struct {
	Mode    string
	Address string
	Gateway string
	DNS     []string
	Source  string
}

// NetConfigOps holds optional wired IPv4 configuration read/write callbacks.
type NetConfigOps struct {
	Get       func(ctx context.Context) (NetConfigSummary, error)
	SetDHCP   func(ctx context.Context) error
	SetStatic func(ctx context.Context, address, gateway string, dns []string) (NetConfigSummary, error)
}

// Command allows callers to register additional simple tools on the shell.
type Command struct {
	Name  string
	Usage string
	Help  string
	Run   func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int
}

// Tools holds optional runtime/hardware callbacks used by built-in tools.
type Tools struct {
	ConsoleLog    *serial.LogRing
	Now           func() time.Time
	NetworkInfo   func() (NetworkStatus, bool)
	NetConfig     *NetConfigOps
	NetDiag       *NetDiagOps
	SMB           *SMBOps
	Storage       *StorageOps
	Boot          *BootOps
	FSCheck       *FSCheckOps
	CaptureScreen func(ctx context.Context) (*image.RGBA, string, error)
	Hardware      *HardwareOps
	Core          *CoreOps
	Packages      *PackageOps
	SSH           *SSHOps
	DevMode       *DevModeOps
	SystemInfo    func() []InfoRow
	ListPackages  func(ctx context.Context) ([]PackageSummary, error)
	Reboot        func() error
	PowerOff      func() error
}

// Config configures a shell Session.
type Config struct {
	FS            FS
	Hostname      string
	Username      string
	Banner        string
	MaxWriteBytes int64
	Tools         Tools
	ExtraCommands []Command
}

// Session holds per-connection shell state (working directory and history).
type Session struct {
	cfg         Config
	cwd         string
	extra       map[string]Command
	interactive bool
}

// NewSession constructs a new shell session rooted at "/".
func NewSession(cfg Config) *Session {
	if cfg.Hostname == "" {
		cfg.Hostname = "fes"
	}
	if cfg.Username == "" {
		cfg.Username = "fes"
	}
	if cfg.MaxWriteBytes <= 0 {
		cfg.MaxWriteBytes = DefaultMaxWriteBytes
	}
	s := &Session{
		cfg: cfg,
		cwd: "/",
	}
	if len(cfg.ExtraCommands) > 0 {
		s.extra = make(map[string]Command, len(cfg.ExtraCommands))
		for _, c := range cfg.ExtraCommands {
			if c.Name != "" && c.Run != nil {
				s.extra[c.Name] = c
			}
		}
	}
	return s
}

func (s *Session) maxWriteBytes() int64 {
	if s.cfg.MaxWriteBytes <= 0 {
		return DefaultMaxWriteBytes
	}
	return s.cfg.MaxWriteBytes
}

func (s *Session) prompt() string {
	return fmt.Sprintf("%s@%s:%s$ ", s.cfg.Username, s.cfg.Hostname, s.cwd)
}

// RunInteractive runs an interactive REPL over rw. When pty is true, a minimal
// VT100 line editor and LF->CRLF translation are enabled.
func (s *Session) RunInteractive(ctx context.Context, rw io.ReadWriter, pty bool) int {
	s.interactive = true
	defer func() { s.interactive = false }()
	var out io.Writer = rw
	if pty {
		out = crlfWriter{w: rw}
	}
	if s.cfg.Banner != "" {
		_, _ = fmt.Fprintln(out, s.cfg.Banner)
	}
	ed := newLineEditor(rw, rw, pty)
	lastCode := 0
	for {
		if ctx.Err() != nil {
			return lastCode
		}
		line, err := ed.readLine(s.prompt())
		if err != nil {
			return lastCode
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		args, parseErr := parseCommand(line)
		if parseErr != nil {
			fmt.Fprintf(out, "shell: %v\n", parseErr)
			lastCode = 1
			continue
		}
		if len(args) == 0 {
			continue
		}
		if args[0] == "exit" || args[0] == "quit" {
			return 0
		}
		lastCode = s.dispatch(ctx, args, rw, out, out)
	}
}

// Exec executes a single command line non-interactively and returns its exit code.
func (s *Session) Exec(ctx context.Context, cmdLine string, stdin io.Reader, stdout, stderr io.Writer) int {
	if stdin == nil {
		stdin = bytes.NewReader(nil)
	}
	if stdout == nil {
		stdout = io.Discard
	}
	if stderr == nil {
		stderr = stdout
	}
	cmdLine = strings.TrimSpace(cmdLine)
	if cmdLine == "" {
		return 0
	}
	args, err := parseCommand(cmdLine)
	if err != nil {
		fmt.Fprintf(stderr, "shell: %v\n", err)
		return 1
	}
	if len(args) == 0 {
		return 0
	}
	if args[0] == "exit" || args[0] == "quit" {
		return 0
	}
	return s.dispatch(ctx, args, stdin, stdout, stderr)
}

func (s *Session) dispatch(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	name := args[0]
	rest := args[1:]

	if cmd, ok := s.extra[name]; ok {
		return cmd.Run(ctx, rest, stdin, stdout, stderr)
	}

	switch name {
	case "help":
		return s.cmdHelp(rest, stdout)
	case "pwd":
		fmt.Fprintln(stdout, s.cwd)
		return 0
	case "cd":
		return s.cmdCD(rest, stderr)
	case "ls":
		return s.cmdLS(ctx, rest, stdout, stderr)
	case "stat":
		return s.cmdStat(rest, stdout, stderr)
	case "cat":
		return s.cmdCat(ctx, rest, stdout, stderr)
	case "head":
		return s.cmdHead(ctx, rest, stdout, stderr)
	case "tail":
		return s.cmdTail(ctx, rest, stdout, stderr)
	case "hexdump":
		return s.cmdHexdump(ctx, rest, stdout, stderr)
	case "sha256":
		return s.cmdSHA256(ctx, rest, stdout, stderr)
	case "df":
		return s.cmdDF(ctx, stdout, stderr)
	case "du":
		return s.cmdDU(ctx, rest, stdout, stderr)
	case "find":
		return s.cmdFind(ctx, rest, stdout, stderr)
	case "grep":
		return s.cmdGrep(ctx, rest, stdout, stderr)
	case "unzip":
		return s.cmdUnzip(ctx, rest, stdout, stderr)
	case "fsck":
		return s.cmdFSCheck(ctx, rest, stdout, stderr)
	case "sync":
		return s.cmdSync(ctx, stdout, stderr)
	case "screenshot":
		return s.cmdScreenshot(ctx, rest, stdout, stderr)
	case "mkdir":
		return s.cmdMkdir(ctx, rest, stderr)
	case "rm":
		return s.cmdRM(ctx, rest, stderr)
	case "mv":
		return s.cmdMV(ctx, rest, stderr)
	case "cp":
		return s.cmdCP(ctx, rest, stdout, stderr)
	case "write":
		return s.cmdWrite(ctx, rest, stdin, stdout, stderr)
	case "scp":
		return s.cmdSCP(ctx, rest, stdin, stdout, stderr)
	case "dmesg":
		return s.cmdDmesg(rest, stdout, stderr)
	case "status", "diag":
		return s.cmdStatus(stdout)
	case "net":
		return s.cmdNet(ctx, rest, stdout, stderr)
	case "smb":
		return s.cmdSMB(ctx, rest, stdout, stderr)
	case "storage":
		return s.cmdStorage(ctx, rest, stdout, stderr)
	case "bios":
		return s.cmdBIOS(ctx, rest, stdout, stderr)
	case "ping":
		return s.cmdPing(ctx, rest, stdout, stderr)
	case "dns":
		return s.cmdDNS(ctx, rest, stdout, stderr)
	case "ntp":
		return s.cmdNTP(ctx, rest, stdout, stderr)
	case "usb", "lsusb":
		return s.cmdUSB(ctx, rest, stdout, stderr)
	case "hdmi":
		return s.cmdHDMI(ctx, rest, stdout, stderr)
	case "audio":
		return s.cmdAudio(ctx, rest, stdout, stderr)
	case "bt":
		return s.cmdBT(ctx, rest, stdout, stderr)
	case "core":
		return s.cmdCore(ctx, rest, stdout, stderr)
	case "ssh":
		return s.cmdSSH(ctx, rest, stdout, stderr)
	case "devmode":
		return s.cmdDevMode(ctx, rest, stdout, stderr)
	case "boot":
		return s.cmdBoot(ctx, rest, stdout, stderr)
	case "backup":
		return s.cmdBackup(ctx, rest, stdout, stderr)
	case "restore":
		return s.cmdRestore(ctx, rest, stdout, stderr)
	case "clear":
		_, _ = io.WriteString(stdout, "\x1b[2J\x1b[H")
		return 0
	case "date":
		return s.cmdDate(stdout)
	case "packages":
		return s.cmdPackages(ctx, rest, stdout, stderr)
	case "uname":
		fmt.Fprintf(stdout, "FesOS %s %s/%s\n", s.cfg.Hostname, runtime.GOOS, runtime.GOARCH)
		return 0
	case "echo":
		fmt.Fprintln(stdout, strings.Join(rest, " "))
		return 0
	case "reboot":
		return s.cmdReboot(stdout, stderr)
	case "poweroff":
		return s.cmdPowerOff(stdout, stderr)
	default:
		fmt.Fprintf(stderr, "shell: unknown command %q (type 'help')\n", name)
		return 127
	}
}

type builtinDoc struct {
	name  string
	usage string
	help  string
}

var builtinDocs = []builtinDoc{
	{"help", "help [cmd]", "List commands or show usage"},
	{"pwd", "pwd", "Print working directory"},
	{"cd", "cd [dir]", "Change working directory"},
	{"ls", "ls [-l] [-a] [path...]", "List directory entries"},
	{"stat", "stat <path>", "Show file metadata"},
	{"cat", "cat <path...>", "Write file contents to stdout"},
	{"head", "head [-n lines] <path>", "Show first lines of a file"},
	{"tail", "tail [-n lines] <path>", "Show last lines of a file"},
	{"hexdump", "hexdump [-n bytes] [-s offset] <path>", "Hex dump of a file"},
	{"sha256", "sha256 <path...>", "Compute SHA-256 digest"},
	{"df", "df", "Show filesystem free space"},
	{"du", "du [-s] [path...]", "Show directory/file sizes"},
	{"find", "find [path] [-name glob] [-type f|d]", "Search files and directories"},
	{"grep", "grep [-i] [-n] [-l] <pattern> <path...>", "Search lines inside files"},
	{"unzip", "unzip [-l] <archive.zip> [-d dest]", "List or extract a zip archive"},
	{"fsck", "fsck [-y|--fix] [fat|ext4|all] | status | log | schedule [fat|all] [--return fesos|linux] [--reboot] | cancel", "Check/repair FAT32/ext4 or schedule offline boot repair"},
	{"sync", "sync", "Flush pending storage writes"},
	{"screenshot", "screenshot [--raw] [-|path]", "Capture current screen as PNG"},
	{"mkdir", "mkdir [-p] <dir...>", "Create directory (writable storage)"},
	{"rm", "rm [-r] <path...>", "Remove file or directory (writable storage)"},
	{"mv", "mv <src> <dst>", "Rename or move file/directory (writable storage)"},
	{"cp", "cp [-r] <src> <dst>", "Copy file or directory recursively (-r) (writable storage)"},
	{"write", "write <path>", "Write stdin bytes to file (writable storage)"},
	{"scp", "scp -t|-f [-r] [-p] <path>", "SCP file transfer handler"},
	{"dmesg", "dmesg [-n lines]", "Show recent console log ring buffer"},
	{"status", "status", "Show system diagnostics (alias: diag)"},
	{"net", "net [status|dhcp|static ...]", "Show or configure wired network"},
	{"smb", "smb [status|mount|unmount|save|clear]", "Mount or configure a NAS/SMB share at /smb0"},
	{"storage", "storage [status|expand|cleanup]", "Inspect FESDATA3 partition, expand free SD space, or clean staged temp files"},
	{"bios", "bios [status|verify|scan|import]", "Check, verify, scan, or import system BIOS/firmware from USB0:/SMB0:"},
	{"ping", "ping [-c count] [-W timeout_ms] <host|ip>", "Send ICMP echo requests"},
	{"dns", "dns <host> [@server]", "Resolve IPv4 A records"},
	{"ntp", "ntp [status|sync]", "Inspect or trigger SNTP time sync"},
	{"usb", "usb [status|eject]", "List USB devices or eject /usb0 (alias: lsusb)"},
	{"hdmi", "hdmi [status|reinit]", "Inspect or re-initialize HDMI output"},
	{"audio", "audio [status|test [left|right|both|sweep]]", "Inspect audio path or play L/R stereo test tone"},
	{"bt", "bt [status|pair [secs]|stop|forget <mac>]", "Inspect or manage Bluetooth devices"},
	{"core", "core [status|media|stop]", "Inspect or stop active FPGA core"},
	{"ssh", "ssh [status|enable|password|port|disable]", "Inspect or configure FES/SSH.JSON"},
	{"devmode", "devmode [status|on|off|hold on|hold off]", "Inspect or toggle Developer Mode (live SSH)"},
	{"boot", "boot [status|next|default|switch|rollback]", "Inspect, update, or roll back dual-boot"},
	{"backup", "backup [list|<dest.zip>]", "List or back up user settings and saves"},
	{"restore", "restore [-l] <archive.zip>", "Inspect or restore a user data backup"},
	{"clear", "clear", "Clear terminal screen (Ctrl-L)"},
	{"date", "date", "Show current UTC time"},
	{"packages", "packages [list|install [--select] <path.fcore>|select <core> <pkg>|rm <pkg>|refresh]", "List, install, select, remove, or refresh core packages"},
	{"uname", "uname", "Show runtime identity"},
	{"echo", "echo [text...]", "Print arguments"},
	{"reboot", "reboot", "Reboot the console"},
	{"poweroff", "poweroff", "Power off the console"},
	{"exit", "exit", "Close the session (alias: quit)"},
}

func (s *Session) cmdHelp(args []string, stdout io.Writer) int {
	if len(args) > 0 {
		target := args[0]
		for _, d := range builtinDocs {
			if d.name == target {
				fmt.Fprintf(stdout, "%s — %s\n", d.usage, d.help)
				return 0
			}
		}
		if c, ok := s.extra[target]; ok {
			fmt.Fprintf(stdout, "%s — %s\n", c.Usage, c.Help)
			return 0
		}
		fmt.Fprintf(stdout, "help: unknown command %q\n", target)
		return 1
	}
	fmt.Fprintln(stdout, "Built-in commands (simple shell; no pipes/globs/scripts):")
	for _, d := range builtinDocs {
		fmt.Fprintf(stdout, "  %-28s %s\n", d.usage, d.help)
	}
	if len(s.extra) > 0 {
		names := make([]string, 0, len(s.extra))
		for k := range s.extra {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			c := s.extra[k]
			fmt.Fprintf(stdout, "  %-28s %s\n", c.Usage, c.Help)
		}
	}
	return 0
}

func (s *Session) requireFS(stderr io.Writer) bool {
	if s.cfg.FS == nil {
		fmt.Fprintln(stderr, "shell: no filesystem mounted")
		return false
	}
	return true
}

func (s *Session) requireWritable(stderr io.Writer) bool {
	if !s.requireFS(stderr) {
		return false
	}
	if !s.cfg.FS.Writable() {
		fmt.Fprintln(stderr, "shell: read-only filesystem")
		return false
	}
	return true
}

func (s *Session) cmdCD(args []string, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	target := "/"
	if len(args) > 0 {
		target = args[0]
	}
	display, fsPath, err := ResolvePath(s.cwd, target)
	if err != nil {
		fmt.Fprintf(stderr, "cd: %v\n", err)
		return 1
	}
	info, err := s.cfg.FS.Stat(fsPath)
	if err != nil {
		fmt.Fprintf(stderr, "cd: %s: %v\n", display, err)
		return 1
	}
	if !info.IsDir() {
		fmt.Fprintf(stderr, "cd: %s: not a directory\n", display)
		return 1
	}
	s.cwd = display
	return 0
}

func (s *Session) cmdLS(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	var longFmt, showAll bool
	var targets []string
	for _, a := range args {
		if len(a) > 1 && a[0] == '-' && len(targets) == 0 {
			for _, f := range a[1:] {
				switch f {
				case 'l':
					longFmt = true
				case 'a':
					showAll = true
				default:
					fmt.Fprintf(stderr, "ls: unknown flag -%c\n", f)
					return 1
				}
			}
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		targets = []string{s.cwd}
	}
	exitCode := 0
	for i, raw := range targets {
		if ctx.Err() != nil {
			return 1
		}
		display, fsPath, err := ResolvePath(s.cwd, raw)
		if err != nil {
			fmt.Fprintf(stderr, "ls: %v\n", err)
			exitCode = 1
			continue
		}
		info, err := s.cfg.FS.Stat(fsPath)
		if err != nil {
			fmt.Fprintf(stderr, "ls: %s: %v\n", display, err)
			exitCode = 1
			continue
		}
		if !info.IsDir() {
			printEntry(stdout, info.Name(), info, longFmt)
			continue
		}
		if len(targets) > 1 {
			if i > 0 {
				fmt.Fprintln(stdout)
			}
			fmt.Fprintf(stdout, "%s:\n", display)
		}
		entries, err := s.cfg.FS.ReadDir(fsPath)
		if err != nil {
			fmt.Fprintf(stderr, "ls: %s: %v\n", display, err)
			exitCode = 1
			continue
		}
		sort.Slice(entries, func(a, b int) bool {
			return strings.ToLower(entries[a].Name()) < strings.ToLower(entries[b].Name())
		})
		for _, e := range entries {
			if !showAll && strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if !longFmt {
				suffix := ""
				if e.IsDir() {
					suffix = "/"
				}
				fmt.Fprintf(stdout, "%s%s\n", e.Name(), suffix)
				continue
			}
			ei, err := e.Info()
			if err != nil {
				fmt.Fprintf(stdout, "?????????? %10s %s\n", "?", e.Name())
				continue
			}
			printEntry(stdout, e.Name(), ei, true)
		}
	}
	return exitCode
}

func printEntry(w io.Writer, name string, info fs.FileInfo, longFmt bool) {
	if !longFmt {
		suffix := ""
		if info.IsDir() {
			suffix = "/"
		}
		fmt.Fprintf(w, "%s%s\n", name, suffix)
		return
	}
	mode := "-rw-r--r--"
	if info.IsDir() {
		mode = "drwxr-xr-x"
	}
	ts := info.ModTime()
	tsStr := "-"
	if !ts.IsZero() {
		tsStr = ts.UTC().Format("2006-01-02 15:04")
	}
	fmt.Fprintf(w, "%s %10d %s %s\n", mode, info.Size(), tsStr, name)
}

func (s *Session) cmdStat(args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: stat <path>")
		return 1
	}
	display, fsPath, err := ResolvePath(s.cwd, args[0])
	if err != nil {
		fmt.Fprintf(stderr, "stat: %v\n", err)
		return 1
	}
	info, err := s.cfg.FS.Stat(fsPath)
	if err != nil {
		fmt.Fprintf(stderr, "stat: %s: %v\n", display, err)
		return 1
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
	}
	fmt.Fprintf(stdout, "Path: %s\nType: %s\nSize: %d\nMode: %s\nModTime: %s\n",
		display, kind, info.Size(), info.Mode(), info.ModTime().UTC().Format(time.RFC3339))
	return 0
}

func (s *Session) cmdCat(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: cat <path...>")
		return 1
	}
	buf := make([]byte, streamChunkSize)
	exitCode := 0
	for _, raw := range args {
		display, fsPath, err := ResolvePath(s.cwd, raw)
		if err != nil {
			fmt.Fprintf(stderr, "cat: %v\n", err)
			exitCode = 1
			continue
		}
		if err := s.streamFile(ctx, fsPath, stdout, buf); err != nil {
			fmt.Fprintf(stderr, "cat: %s: %v\n", display, err)
			exitCode = 1
		}
	}
	return exitCode
}

func (s *Session) streamFile(ctx context.Context, fsPath string, dst io.Writer, buf []byte) error {
	f, err := s.cfg.FS.Open(fsPath)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err == nil && info.IsDir() {
		return errors.New("is a directory")
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := f.Read(buf)
		if n > 0 {
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				return wErr
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				return nil
			}
			return readErr
		}
	}
}

func parseCountFlag(args []string, flagName string, defaultVal int) (int, []string, error) {
	n := defaultVal
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == flagName && i+1 < len(args) {
			v, err := strconv.Atoi(args[i+1])
			if err != nil || v < 0 {
				return 0, nil, fmt.Errorf("invalid count %q", args[i+1])
			}
			n = v
			i++
			continue
		}
		if strings.HasPrefix(a, flagName) && len(a) > len(flagName) {
			v, err := strconv.Atoi(a[len(flagName):])
			if err != nil || v < 0 {
				return 0, nil, fmt.Errorf("invalid count %q", a[len(flagName):])
			}
			n = v
			continue
		}
		rest = append(rest, a)
	}
	return n, rest, nil
}

func (s *Session) cmdHead(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	n, rest, err := parseCountFlag(args, "-n", 10)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage: head [-n lines] <path>")
		return 1
	}
	display, fsPath, err := ResolvePath(s.cwd, rest[0])
	if err != nil {
		fmt.Fprintf(stderr, "head: %v\n", err)
		return 1
	}
	f, err := s.cfg.FS.Open(fsPath)
	if err != nil {
		fmt.Fprintf(stderr, "head: %s: %v\n", display, err)
		return 1
	}
	defer f.Close()
	if n == 0 {
		return 0
	}
	buf := make([]byte, 4096)
	lines := 0
	for lines < n {
		if ctx.Err() != nil {
			return 1
		}
		nr, rErr := f.Read(buf)
		if nr > 0 {
			chunk := buf[:nr]
			for len(chunk) > 0 && lines < n {
				idx := bytes.IndexByte(chunk, '\n')
				if idx < 0 {
					_, _ = stdout.Write(chunk)
					break
				}
				_, _ = stdout.Write(chunk[:idx+1])
				chunk = chunk[idx+1:]
				lines++
			}
		}
		if rErr != nil {
			if rErr != io.EOF {
				fmt.Fprintf(stderr, "head: %s: %v\n", display, rErr)
				return 1
			}
			break
		}
	}
	return 0
}

func (s *Session) cmdTail(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	n, rest, err := parseCountFlag(args, "-n", 10)
	if err != nil || len(rest) != 1 {
		fmt.Fprintln(stderr, "usage: tail [-n lines] <path>")
		return 1
	}
	display, fsPath, err := ResolvePath(s.cwd, rest[0])
	if err != nil {
		fmt.Fprintf(stderr, "tail: %v\n", err)
		return 1
	}
	f, err := s.cfg.FS.Open(fsPath)
	if err != nil {
		fmt.Fprintf(stderr, "tail: %s: %v\n", display, err)
		return 1
	}
	defer f.Close()
	if n == 0 {
		return 0
	}
	const maxTailBuf = 64 << 10
	var tailBuf []byte
	buf := make([]byte, 4096)
	for {
		if ctx.Err() != nil {
			return 1
		}
		nr, rErr := f.Read(buf)
		if nr > 0 {
			tailBuf = append(tailBuf, buf[:nr]...)
			if len(tailBuf) > maxTailBuf {
				tailBuf = append([]byte(nil), tailBuf[len(tailBuf)-maxTailBuf:]...)
			}
		}
		if rErr != nil {
			if rErr != io.EOF {
				fmt.Fprintf(stderr, "tail: %s: %v\n", display, rErr)
				return 1
			}
			break
		}
	}
	lines := bytes.Split(tailBuf, []byte{'\n'})
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for _, ln := range lines {
		_, _ = stdout.Write(ln)
		_, _ = stdout.Write([]byte{'\n'})
	}
	return 0
}

func (s *Session) cmdHexdump(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	limit := 256
	offset := int64(0)
	var rest []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-n":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: hexdump [-n bytes] [-s offset] <path>")
				return 1
			}
			v, err := strconv.Atoi(args[i+1])
			if err != nil || v < 0 || v > 1<<20 {
				fmt.Fprintln(stderr, "hexdump: invalid -n value")
				return 1
			}
			limit = v
			i++
		case "-s":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "usage: hexdump [-n bytes] [-s offset] <path>")
				return 1
			}
			v, err := strconv.ParseInt(args[i+1], 0, 64)
			if err != nil || v < 0 {
				fmt.Fprintln(stderr, "hexdump: invalid -s value")
				return 1
			}
			offset = v
			i++
		default:
			rest = append(rest, args[i])
		}
	}
	if len(rest) != 1 {
		fmt.Fprintln(stderr, "usage: hexdump [-n bytes] [-s offset] <path>")
		return 1
	}
	display, fsPath, err := ResolvePath(s.cwd, rest[0])
	if err != nil {
		fmt.Fprintf(stderr, "hexdump: %v\n", err)
		return 1
	}
	f, err := s.cfg.FS.Open(fsPath)
	if err != nil {
		fmt.Fprintf(stderr, "hexdump: %s: %v\n", display, err)
		return 1
	}
	defer f.Close()

	if offset > 0 {
		if seeker, ok := f.(io.Seeker); ok {
			if _, err := seeker.Seek(offset, io.SeekStart); err != nil {
				fmt.Fprintf(stderr, "hexdump: seek: %v\n", err)
				return 1
			}
		} else {
			if _, err := io.CopyN(io.Discard, f, offset); err != nil && err != io.EOF {
				fmt.Fprintf(stderr, "hexdump: skip: %v\n", err)
				return 1
			}
		}
	}
	data := make([]byte, limit)
	nr, rErr := io.ReadFull(f, data)
	if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
		fmt.Fprintf(stderr, "hexdump: %s: %v\n", display, rErr)
		return 1
	}
	data = data[:nr]
	for off := 0; off < len(data); off += 16 {
		if ctx.Err() != nil {
			return 1
		}
		end := min(off+16, len(data))
		fmt.Fprintf(stdout, "%08x  ", uint64(offset)+uint64(off))
		for i := 0; i < 16; i++ {
			if off+i < end {
				fmt.Fprintf(stdout, "%02x ", data[off+i])
			} else {
				io.WriteString(stdout, "   ")
			}
			if i == 7 {
				io.WriteString(stdout, " ")
			}
		}
		io.WriteString(stdout, " |")
		for _, b := range data[off:end] {
			if b >= 0x20 && b < 0x7f {
				fmt.Fprintf(stdout, "%c", b)
			} else {
				io.WriteString(stdout, ".")
			}
		}
		io.WriteString(stdout, "|\n")
	}
	return 0
}

func (s *Session) cmdSHA256(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: sha256 <path...>")
		return 1
	}
	buf := make([]byte, streamChunkSize)
	exitCode := 0
	for _, raw := range args {
		display, fsPath, err := ResolvePath(s.cwd, raw)
		if err != nil {
			fmt.Fprintf(stderr, "sha256: %v\n", err)
			exitCode = 1
			continue
		}
		h := sha256.New()
		if err := s.streamFile(ctx, fsPath, h, buf); err != nil {
			fmt.Fprintf(stderr, "sha256: %s: %v\n", display, err)
			exitCode = 1
			continue
		}
		fmt.Fprintf(stdout, "%s  %s\n", hex.EncodeToString(h.Sum(nil)), display)
	}
	return exitCode
}

func (s *Session) cmdDF(ctx context.Context, stdout, stderr io.Writer) int {
	if !s.requireFS(stderr) {
		return 1
	}
	stats, err := s.cfg.FS.StatFS(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "df: %v\n", err)
		return 1
	}
	if len(stats) == 0 {
		fmt.Fprintln(stdout, "df: filesystem statistics unavailable")
		return 0
	}
	fmt.Fprintf(stdout, "%-12s %-8s %10s %10s %10s %-4s %s\n", "Mount", "Type", "Total", "Used", "Free", "Mode", "Label")
	for _, st := range stats {
		mode := "ro"
		if st.Writable {
			mode = "rw"
		}
		label := st.Label
		if st.Dirty {
			if label != "" {
				label += " (dirty)"
			} else {
				label = "(dirty)"
			}
		}
		fmt.Fprintf(stdout, "%-12s %-8s %10s %10s %10s %-4s %s\n",
			st.Mount, st.FSType, formatBytes(st.TotalBytes), formatBytes(st.UsedBytes), formatBytes(st.FreeBytes), mode, label)
	}
	return 0
}

func formatBytes(n uint64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1fG", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}

func (s *Session) cmdMkdir(ctx context.Context, args []string, stderr io.Writer) int {
	if !s.requireWritable(stderr) {
		return 1
	}
	var targets []string
	for _, a := range args {
		if a == "-p" && len(targets) == 0 {
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		fmt.Fprintln(stderr, "usage: mkdir [-p] <dir...>")
		return 1
	}
	exitCode := 0
	for _, raw := range targets {
		display, fsPath, err := ResolvePath(s.cwd, raw)
		if err != nil {
			fmt.Fprintf(stderr, "mkdir: %v\n", err)
			exitCode = 1
			continue
		}
		if fsPath == "." {
			continue
		}
		if err := s.cfg.FS.MkdirAll(ctx, fsPath); err != nil {
			fmt.Fprintf(stderr, "mkdir: %s: %v\n", display, err)
			exitCode = 1
			continue
		}
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "mkdir: flush: %v\n", err)
		return 1
	}
	return exitCode
}

func (s *Session) cmdRM(ctx context.Context, args []string, stderr io.Writer) int {
	if !s.requireWritable(stderr) {
		return 1
	}
	recursive := false
	var targets []string
	for _, a := range args {
		if len(a) > 1 && a[0] == '-' && len(targets) == 0 {
			for _, f := range a[1:] {
				switch f {
				case 'r', 'R':
					recursive = true
				case 'f':
					// Ignored; errors still reported cleanly unless missing.
				default:
					fmt.Fprintf(stderr, "rm: unknown flag -%c\n", f)
					return 1
				}
			}
			continue
		}
		targets = append(targets, a)
	}
	if len(targets) == 0 {
		fmt.Fprintln(stderr, "usage: rm [-r] <path...>")
		return 1
	}
	exitCode := 0
	for _, raw := range targets {
		display, fsPath, err := ResolvePath(s.cwd, raw)
		if err != nil {
			fmt.Fprintf(stderr, "rm: %v\n", err)
			exitCode = 1
			continue
		}
		if fsPath == "." {
			fmt.Fprintln(stderr, "rm: refusing to remove /")
			exitCode = 1
			continue
		}
		if pr, ok := s.cfg.FS.(interface{ IsProtectedRoot(string) bool }); ok && pr.IsProtectedRoot(fsPath) {
			fmt.Fprintf(stderr, "rm: refusing to remove protected mount %s\n", display)
			exitCode = 1
			continue
		}
		if err := s.removeEntry(ctx, fsPath, recursive); err != nil {
			fmt.Fprintf(stderr, "rm: %s: %v\n", display, err)
			exitCode = 1
		}
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "rm: flush: %v\n", err)
		return 1
	}
	return exitCode
}

func (s *Session) removeEntry(ctx context.Context, fsPath string, recursive bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := s.cfg.FS.Stat(fsPath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return s.cfg.FS.RemoveFile(ctx, fsPath)
	}
	if !recursive {
		return errors.New("is a directory (use -r)")
	}
	entries, err := s.cfg.FS.ReadDir(fsPath)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := path.Join(fsPath, e.Name())
		if err := s.removeEntry(ctx, child, true); err != nil {
			return err
		}
	}
	return s.cfg.FS.RemoveDir(ctx, fsPath)
}

func (s *Session) cmdMV(ctx context.Context, args []string, stderr io.Writer) int {
	if !s.requireWritable(stderr) {
		return 1
	}
	if len(args) != 2 {
		fmt.Fprintln(stderr, "usage: mv <src> <dst>")
		return 1
	}
	srcDisp, srcFS, err := ResolvePath(s.cwd, args[0])
	if err != nil {
		fmt.Fprintf(stderr, "mv: %v\n", err)
		return 1
	}
	dstDisp, dstFS, err := ResolvePath(s.cwd, args[1])
	if err != nil {
		fmt.Fprintf(stderr, "mv: %v\n", err)
		return 1
	}
	if info, statErr := s.cfg.FS.Stat(dstFS); statErr == nil && info.IsDir() {
		base := path.Base(srcDisp)
		if dstFS == "." {
			dstFS = base
		} else {
			dstFS = path.Join(dstFS, base)
		}
	}
	if err := s.cfg.FS.Rename(ctx, srcFS, dstFS); err != nil {
		fmt.Fprintf(stderr, "mv: %s -> %s: %v\n", srcDisp, dstDisp, err)
		return 1
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "mv: flush: %v\n", err)
		return 1
	}
	return 0
}

func (s *Session) cmdCP(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if !s.requireWritable(stderr) {
		return 1
	}
	recursive := false
	var pos []string
	for _, arg := range args {
		switch arg {
		case "-r", "-R":
			recursive = true
		default:
			if strings.HasPrefix(arg, "-") {
				fmt.Fprintln(stderr, "usage: cp [-r] <src> <dst>")
				return 1
			}
			pos = append(pos, arg)
		}
	}
	if len(pos) != 2 {
		fmt.Fprintln(stderr, "usage: cp [-r] <src> <dst>")
		return 1
	}
	srcDisp, srcFS, err := ResolvePath(s.cwd, pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "cp: %v\n", err)
		return 1
	}
	dstDisp, dstFS, err := ResolvePath(s.cwd, pos[1])
	if err != nil {
		fmt.Fprintf(stderr, "cp: %v\n", err)
		return 1
	}
	stats, err := CopyTree(ctx, s.cfg.FS, srcFS, dstFS, s.maxWriteBytes(), recursive)
	if err != nil {
		fmt.Fprintf(stderr, "cp: %s -> %s: %v\n", srcDisp, dstDisp, err)
		return 1
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "cp: flush: %v\n", err)
		return 1
	}
	if stats.Dirs > 0 {
		fmt.Fprintf(stdout, "copied %d file(s), %d dir(s) (%s) to %s\n", stats.Files, stats.Dirs, formatBytes(uint64(max(stats.Bytes, 0))), dstDisp)
	}
	return 0
}

func (s *Session) cmdWrite(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if !s.requireWritable(stderr) {
		return 1
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "usage: write <path>  (reads data from stdin)")
		return 1
	}
	display, fsPath, err := ResolvePath(s.cwd, args[0])
	if err != nil {
		fmt.Fprintf(stderr, "write: %v\n", err)
		return 1
	}
	if fsPath == "." {
		fmt.Fprintln(stderr, "write: cannot overwrite /")
		return 1
	}
	limit := s.maxWriteBytes()
	data, err := io.ReadAll(io.LimitReader(stdin, limit+1))
	if err != nil {
		fmt.Fprintf(stderr, "write: read stdin: %v\n", err)
		return 1
	}
	if int64(len(data)) > limit {
		fmt.Fprintf(stderr, "write: %s: %v (max %d bytes)\n", display, ErrTooLarge, limit)
		return 1
	}
	if err := s.cfg.FS.ReplaceFile(ctx, fsPath, data); err != nil {
		fmt.Fprintf(stderr, "write: %s: %v\n", display, err)
		return 1
	}
	if err := s.cfg.FS.Flush(); err != nil {
		fmt.Fprintf(stderr, "write: flush: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %d bytes to %s\n", len(data), display)
	return 0
}

func (s *Session) cmdDmesg(args []string, stdout, stderr io.Writer) int {
	if s.cfg.Tools.ConsoleLog == nil {
		fmt.Fprintln(stderr, "dmesg: console log unavailable")
		return 1
	}
	n, rest, err := parseCountFlag(args, "-n", 100)
	if err != nil || len(rest) != 0 {
		fmt.Fprintln(stderr, "usage: dmesg [-n lines]")
		return 1
	}
	snap := s.cfg.Tools.ConsoleLog.Snapshot(0, serial.ConsoleLogRingSize)
	if len(snap.Data) == 0 {
		return 0
	}
	lines := bytes.Split(snap.Data, []byte{'\n'})
	if len(lines) > 0 && len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for _, ln := range lines {
		_, _ = stdout.Write(bytes.TrimSuffix(ln, []byte{'\r'}))
		_, _ = stdout.Write([]byte{'\n'})
	}
	return 0
}

func (s *Session) cmdStatus(stdout io.Writer) int {
	if s.cfg.Tools.SystemInfo != nil {
		for _, row := range s.cfg.Tools.SystemInfo() {
			fmt.Fprintf(stdout, "%-18s %s\n", row.Key+":", row.Value)
		}
		return 0
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	fmt.Fprintf(stdout, "%-18s %s/%s\n", "Platform:", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(stdout, "%-18s %d\n", "Goroutines:", runtime.NumGoroutine())
	fmt.Fprintf(stdout, "%-18s %s\n", "HeapAlloc:", formatBytes(ms.HeapAlloc))
	return 0
}

func (s *Session) cmdNet(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if s.cfg.Tools.NetworkInfo == nil {
			fmt.Fprintln(stdout, "net: network status unavailable")
		} else if st, ok := s.cfg.Tools.NetworkInfo(); !ok {
			if s.cfg.Tools.NetConfig != nil {
				fmt.Fprintln(stdout, "net: network unavailable")
			} else {
				fmt.Fprintln(stdout, "net: disconnected")
			}
		} else {
			fmt.Fprintf(stdout, "%-14s %s\n", "Address:", st.Address)
			if st.Gateway != "" {
				fmt.Fprintf(stdout, "%-14s %s\n", "Gateway:", st.Gateway)
			}
			fmt.Fprintf(stdout, "%-14s %s\n", "MAC:", st.MAC)
			fmt.Fprintf(stdout, "%-14s %t\n", "DHCP:", st.DHCP)
			if st.DHCP {
				if st.DHCPServer != "" {
					fmt.Fprintf(stdout, "%-14s %s\n", "DHCP Server:", st.DHCPServer)
				}
				if st.LeaseRemain > 0 {
					fmt.Fprintf(stdout, "%-14s %s\n", "Lease Left:", st.LeaseRemain.Round(time.Second))
				}
			}
			if st.RXBytes > 0 || st.TXBytes > 0 {
				fmt.Fprintf(stdout, "%-14s %d packets (%s)\n", "RX:", st.RXPackets, formatBytes(st.RXBytes))
				fmt.Fprintf(stdout, "%-14s %d packets (%s)\n", "TX:", st.TXPackets, formatBytes(st.TXBytes))
			} else {
				fmt.Fprintf(stdout, "%-14s %d packets\n", "RX:", st.RXPackets)
				fmt.Fprintf(stdout, "%-14s %d packets\n", "TX:", st.TXPackets)
			}
			for _, row := range st.Extra {
				fmt.Fprintf(stdout, "%-14s %s\n", row.Key+":", row.Value)
			}
		}
		if s.cfg.Tools.NetConfig != nil && s.cfg.Tools.NetConfig.Get != nil {
			cfg, err := s.cfg.Tools.NetConfig.Get(ctx)
			if err != nil {
				fmt.Fprintf(stderr, "net: saved config: %v\n", err)
				return 1
			}
			fmt.Fprintf(stdout, "%-14s %s\n", "Saved Mode:", cfg.Mode)
			if cfg.Address != "" {
				fmt.Fprintf(stdout, "%-14s %s\n", "Saved Addr:", cfg.Address)
			}
			if cfg.Gateway != "" {
				fmt.Fprintf(stdout, "%-14s %s\n", "Saved GW:", cfg.Gateway)
			}
			if len(cfg.DNS) > 0 {
				fmt.Fprintf(stdout, "%-14s %s\n", "Saved DNS:", strings.Join(cfg.DNS, ", "))
			}
			if cfg.Source != "" {
				fmt.Fprintf(stdout, "%-14s %s\n", "Config Src:", cfg.Source)
			}
		}
		return 0
	case "dhcp":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: net dhcp")
			return 1
		}
		if s.cfg.Tools.NetConfig == nil || s.cfg.Tools.NetConfig.SetDHCP == nil {
			fmt.Fprintln(stderr, "net: network configuration unavailable")
			return 1
		}
		if err := s.cfg.Tools.NetConfig.SetDHCP(ctx); err != nil {
			fmt.Fprintf(stderr, "net: dhcp: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "Saved DHCP network config (reboot to apply).")
		return 0
	case "static":
		if len(args) < 3 {
			fmt.Fprintln(stderr, "usage: net static <ip[/prefix]> <gateway> [dns...]")
			return 1
		}
		if s.cfg.Tools.NetConfig == nil || s.cfg.Tools.NetConfig.SetStatic == nil {
			fmt.Fprintln(stderr, "net: network configuration unavailable")
			return 1
		}
		cfg, err := s.cfg.Tools.NetConfig.SetStatic(ctx, args[1], args[2], args[3:])
		if err != nil {
			fmt.Fprintf(stderr, "net: static: %v\n", err)
			return 1
		}
		dnsText := ""
		if len(cfg.DNS) > 0 {
			dnsText = " dns=" + strings.Join(cfg.DNS, ",")
		}
		fmt.Fprintf(stdout, "Saved static network config: address=%s gateway=%s%s (reboot to apply).\n", cfg.Address, cfg.Gateway, dnsText)
		return 0
	default:
		fmt.Fprintln(stderr, "usage: net [status | dhcp | static <ip[/prefix]> <gateway> [dns...]]")
		return 1
	}
}

func printBootStatus(stdout io.Writer, st BootStatus) {
	def := st.Default
	if def == "" {
		def = "(unset)"
	}
	next := st.Next
	if next == "" {
		next = "(none)"
	}
	fmt.Fprintf(stdout, "%-14s %s\n", "Default:", def)
	fmt.Fprintf(stdout, "%-14s %s\n", "Next:", next)
	if st.Source != "" {
		fmt.Fprintf(stdout, "%-14s %s\n", "Source:", st.Source)
	}
	if st.TrialState != "" {
		fmt.Fprintf(stdout, "%-14s %s\n", "Trial:", st.TrialState)
	}
	if st.BackupAvail {
		fmt.Fprintf(stdout, "%-14s %t\n", "Backup:", st.BackupAvail)
	}
}

func validBootTarget(t string) bool {
	return t == "linux" || t == "fesos"
}

func (s *Session) cmdBoot(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if s.cfg.Tools.Boot == nil {
		fmt.Fprintln(stderr, "boot: dual-boot configuration unavailable")
		return 1
	}
	sub := "status"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "status":
		if len(args) > 1 {
			fmt.Fprintln(stderr, "usage: boot [status]")
			return 1
		}
		if s.cfg.Tools.Boot.Status == nil {
			fmt.Fprintln(stderr, "boot: status unavailable")
			return 1
		}
		st, err := s.cfg.Tools.Boot.Status(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "boot: %v\n", err)
			return 1
		}
		printBootStatus(stdout, st)
		return 0
	case "next":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: boot next <linux|fesos|clear>")
			return 1
		}
		if args[1] == "clear" {
			if s.cfg.Tools.Boot.ClearNext == nil {
				fmt.Fprintln(stderr, "boot: clear unavailable")
				return 1
			}
			st, err := s.cfg.Tools.Boot.ClearNext(ctx)
			if err != nil {
				fmt.Fprintf(stderr, "boot: %v\n", err)
				return 1
			}
			printBootStatus(stdout, st)
			return 0
		}
		if !validBootTarget(args[1]) {
			fmt.Fprintf(stderr, "boot: invalid target %q (expected linux, fesos, or clear)\n", args[1])
			return 1
		}
		if s.cfg.Tools.Boot.Set == nil {
			fmt.Fprintln(stderr, "boot: update unavailable")
			return 1
		}
		st, err := s.cfg.Tools.Boot.Set(ctx, args[1], false)
		if err != nil {
			fmt.Fprintf(stderr, "boot: %v\n", err)
			return 1
		}
		printBootStatus(stdout, st)
		return 0
	case "default":
		if len(args) != 2 || !validBootTarget(args[1]) {
			fmt.Fprintln(stderr, "usage: boot default <linux|fesos>")
			return 1
		}
		if s.cfg.Tools.Boot.Set == nil {
			fmt.Fprintln(stderr, "boot: update unavailable")
			return 1
		}
		st, err := s.cfg.Tools.Boot.Set(ctx, args[1], true)
		if err != nil {
			fmt.Fprintf(stderr, "boot: %v\n", err)
			return 1
		}
		printBootStatus(stdout, st)
		return 0
	case "switch":
		if len(args) < 2 || len(args) > 3 || !validBootTarget(args[1]) {
			fmt.Fprintln(stderr, "usage: boot switch <linux|fesos> [--persist]")
			return 1
		}
		persist := false
		if len(args) == 3 {
			if args[2] != "--persist" {
				fmt.Fprintf(stderr, "boot: unknown flag %q\n", args[2])
				return 1
			}
			persist = true
		}
		if s.cfg.Tools.Boot.Switch == nil {
			fmt.Fprintln(stderr, "boot: switch unavailable")
			return 1
		}
		fmt.Fprintf(stdout, "Switching to %s (persist=%t)...\n", args[1], persist)
		if err := s.cfg.Tools.Boot.Switch(ctx, args[1], persist); err != nil {
			fmt.Fprintf(stderr, "boot: switch: %v\n", err)
			return 1
		}
		return 0
	case "rollback":
		rebootNow := false
		for _, a := range args[1:] {
			if a == "--reboot" {
				rebootNow = true
			} else {
				fmt.Fprintln(stderr, "usage: boot rollback [--reboot]")
				return 1
			}
		}
		if s.cfg.Tools.Boot.Rollback == nil {
			fmt.Fprintln(stderr, "boot: rollback unavailable")
			return 1
		}
		res, err := s.cfg.Tools.Boot.Rollback(ctx, rebootNow)
		if err != nil {
			fmt.Fprintf(stderr, "boot rollback: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "Restored FES/UPLOAD.BAK -> FES/UPLOAD.BIN (sha256=%s trial_cleared=%t)\n", res.SHA256, res.TrialCleared)
		if res.Rebooting {
			fmt.Fprintln(stdout, "Rebooting into restored image...")
		} else {
			fmt.Fprintln(stdout, "run 'reboot' to start the restored image")
		}
		return 0
	default:
		fmt.Fprintln(stderr, "usage: boot [status | next <linux|fesos|clear> | default <linux|fesos> | switch <linux|fesos> [--persist] | rollback [--reboot]]")
		return 1
	}
}

func (s *Session) cmdDate(stdout io.Writer) int {
	var now time.Time
	if s.cfg.Tools.Now != nil {
		now = s.cfg.Tools.Now()
	} else {
		now = time.Now().UTC()
	}
	if now.IsZero() {
		fmt.Fprintln(stdout, "unsynced")
		return 0
	}
	fmt.Fprintln(stdout, now.UTC().Format(time.RFC3339))
	return 0
}

const maxPackageInstallBytes = 64 << 20

func (s *Session) cmdPackages(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "list":
		if s.cfg.Tools.ListPackages == nil {
			fmt.Fprintln(stderr, "packages: package store unavailable")
			return 1
		}
		pkgs, err := s.cfg.Tools.ListPackages(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "packages: %v\n", err)
			return 1
		}
		if len(pkgs) == 0 {
			fmt.Fprintln(stdout, "(no installed packages)")
			return 0
		}
		for _, p := range pkgs {
			mark := " "
			if p.Selected {
				mark = "*"
			}
			fmt.Fprintf(stdout, "%s %-20s %-12s %s\n", mark, p.CoreID, p.Version, p.PackageID)
		}
		return 0
	case "install":
		var selectAfter bool
		var pathArg string
		for _, a := range args[1:] {
			switch a {
			case "-s", "--select":
				selectAfter = true
			default:
				if strings.HasPrefix(a, "-") || pathArg != "" {
					fmt.Fprintln(stderr, "usage: packages install [--select] <path.fcore>")
					return 1
				}
				pathArg = a
			}
		}
		if pathArg == "" {
			fmt.Fprintln(stderr, "usage: packages install [--select] <path.fcore>")
			return 1
		}
		if s.cfg.Tools.Packages == nil || s.cfg.Tools.Packages.Install == nil {
			fmt.Fprintln(stderr, "packages: install unavailable")
			return 1
		}
		if !s.requireFS(stderr) {
			return 1
		}
		display, fsPath, err := ResolvePath(s.cwd, pathArg)
		if err != nil {
			fmt.Fprintf(stderr, "packages install: %v\n", err)
			return 1
		}
		f, err := s.cfg.FS.Open(fsPath)
		if err != nil {
			fmt.Fprintf(stderr, "packages install: %s: %v\n", display, err)
			return 1
		}
		info, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			fmt.Fprintf(stderr, "packages install: %s: %v\n", display, statErr)
			return 1
		}
		if info.IsDir() {
			_ = f.Close()
			fmt.Fprintf(stderr, "packages install: %s: is a directory\n", display)
			return 1
		}
		if info.Size() == 0 {
			_ = f.Close()
			fmt.Fprintf(stderr, "packages install: %s: file is empty\n", display)
			return 1
		}
		if info.Size() > maxPackageInstallBytes {
			_ = f.Close()
			fmt.Fprintf(stderr, "packages install: %s: exceeds 64 MiB limit\n", display)
			return 1
		}
		data, readErr := io.ReadAll(io.LimitReader(f, maxPackageInstallBytes+1))
		_ = f.Close()
		if readErr != nil {
			fmt.Fprintf(stderr, "packages install: %s: %v\n", display, readErr)
			return 1
		}
		if err := ctx.Err(); err != nil {
			fmt.Fprintf(stderr, "packages install: %s: %v\n", display, err)
			return 1
		}
		if len(data) == 0 {
			fmt.Fprintf(stderr, "packages install: %s: file is empty\n", display)
			return 1
		}
		if int64(len(data)) > maxPackageInstallBytes {
			fmt.Fprintf(stderr, "packages install: %s: exceeds 64 MiB limit\n", display)
			return 1
		}
		res, err := s.cfg.Tools.Packages.Install(ctx, data, selectAfter)
		if err != nil {
			fmt.Fprintf(stderr, "packages install: %s: %v\n", display, err)
			return 1
		}
		switch {
		case res.Created && res.Selected:
			fmt.Fprintf(stdout, "installed and selected %s %s %s\n", res.CoreID, res.Version, res.PackageID)
		case res.Created && !res.Selected:
			fmt.Fprintf(stdout, "installed %s %s %s\n", res.CoreID, res.Version, res.PackageID)
		case !res.Created && res.Selected:
			fmt.Fprintf(stdout, "already installed; selected %s %s %s\n", res.CoreID, res.Version, res.PackageID)
		default:
			fmt.Fprintf(stdout, "already installed %s %s %s\n", res.CoreID, res.Version, res.PackageID)
		}
		if res.RefreshWarning != "" {
			fmt.Fprintf(stderr, "warning: library refresh failed: %s\n", res.RefreshWarning)
		}
		return 0
	case "select":
		if len(args) != 3 {
			fmt.Fprintln(stderr, "usage: packages select <core_id> <package_id>")
			return 1
		}
		if s.cfg.Tools.Packages == nil || s.cfg.Tools.Packages.Select == nil {
			fmt.Fprintln(stderr, "packages: select unavailable")
			return 1
		}
		if err := s.cfg.Tools.Packages.Select(ctx, args[1], args[2]); err != nil {
			fmt.Fprintf(stderr, "packages select: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "selected %s -> %s\n", args[1], args[2])
		return 0
	case "rm", "remove":
		if len(args) != 2 {
			fmt.Fprintln(stderr, "usage: packages rm <package_id>")
			return 1
		}
		if s.cfg.Tools.Packages == nil || s.cfg.Tools.Packages.Remove == nil {
			fmt.Fprintln(stderr, "packages: remove unavailable")
			return 1
		}
		if err := s.cfg.Tools.Packages.Remove(ctx, args[1]); err != nil {
			fmt.Fprintf(stderr, "packages rm: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "removed %s\n", args[1])
		return 0
	case "refresh":
		if len(args) != 1 {
			fmt.Fprintln(stderr, "usage: packages refresh")
			return 1
		}
		if s.cfg.Tools.Packages == nil || s.cfg.Tools.Packages.Refresh == nil {
			fmt.Fprintln(stderr, "packages: refresh unavailable")
			return 1
		}
		if err := s.cfg.Tools.Packages.Refresh(ctx); err != nil {
			fmt.Fprintf(stderr, "packages refresh: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "refreshed core and game library")
		return 0
	default:
		fmt.Fprintln(stderr, "usage: packages [list|install [--select] <path.fcore>|select <core_id> <package_id>|rm <package_id>|refresh]")
		return 1
	}
}

func (s *Session) cmdReboot(stdout, stderr io.Writer) int {
	if s.cfg.Tools.Reboot == nil {
		fmt.Fprintln(stderr, "reboot: unsupported")
		return 1
	}
	fmt.Fprintln(stdout, "Rebooting...")
	if err := s.cfg.Tools.Reboot(); err != nil {
		fmt.Fprintf(stderr, "reboot: %v\n", err)
		return 1
	}
	return 0
}

func (s *Session) cmdPowerOff(stdout, stderr io.Writer) int {
	if s.cfg.Tools.PowerOff == nil {
		fmt.Fprintln(stderr, "poweroff: unsupported")
		return 1
	}
	fmt.Fprintln(stdout, "Powering off...")
	if err := s.cfg.Tools.PowerOff(); err != nil {
		fmt.Fprintf(stderr, "poweroff: %v\n", err)
		return 1
	}
	return 0
}
