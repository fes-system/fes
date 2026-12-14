// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/computer"
	cg "github.com/fes-system/fes/platform/embedded/tamago/computer/generated"
	g "github.com/fes-system/fes/platform/embedded/tamago/embeddedcontrol/generated"
	"github.com/fes-system/fes/platform/embedded/tamago/internal/tapetest"
)

func tapePublicationRequest(size int) (BridgeSnapshot, computer.InitialTapeRequest) {
	scope := BridgeSnapshot{Capabilities: BridgeCapabilities{15, 2, 12, FabricHandshakeAbsent}, Owner: 17, Generation: 9, ResetMask: 13, MastersContained: true}
	image := make([]byte, size)
	for i := range image {
		image[i] = byte(i*37 + 11)
	}
	var build [16]byte
	b, _ := hex.DecodeString("0123456789abcdef1032547698badcfe")
	copy(build[:], b)
	return scope, computer.InitialTapeRequest{Image: image, Identity: computer.Identity{Build: build, Capabilities: cg.FesComputerCapabilityMediaZx81Tape}, GPO: 0x82000000, CRC32: crc32.ChecksumIEEE(image)}
}

func completedTapeArena(t *testing.T, barrier func() error) (*initialTapeArena, *Region) {
	t.Helper()
	a, err := NewRetainedProgramArena(0x94800000, make([]byte, 8<<20), func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	r, err := a.Reserve([]byte{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	source, binding := bindingFixture(t)
	header, err := encodeProgramBinding(source, binding)
	if err != nil || r.PublishConfiguration(header) != nil || r.Release() != nil {
		t.Fatal("initial program lease did not complete", err)
	}
	tape, err := NewInitialTapeArena(InitialTapeArenaBase, make([]byte, InitialTapeArenaBytes), a, barrier)
	if err != nil {
		t.Fatal(err)
	}
	return tape.state, r
}

// Modeled completion only. The joined test below obtains it from the C engine.
func tapePublicationReply(r computer.InitialTapeRequest, generation uint64) [4]uint64 {
	commands := 49 + 3*((len(r.Image)+511)/512) + (len(r.Image)+1)/2
	bit := r.GPO & cg.FesComputerRequestMask
	if commands%2 != 0 {
		bit ^= cg.FesComputerRequestMask
	}
	gpo := bit | cg.FesComputerOpcodeIdentity<<24 | 15<<16
	return [4]uint64{0, uint64(g.FesEmbeddedTapeTag)<<32 | uint64(len(r.Image)), generation, uint64(r.CRC32)<<32 | uint64(gpo)}
}

func tapeStepReply(request computer.InitialTapeRequest, generation, operation uint64) [4]uint64 {
	if operation&255 == uint64(g.FesEmbeddedTapeAbort) {
		return [4]uint64{uint64(g.FesEmbeddedTapeCancelled), uint64(g.FesEmbeddedTapeTag) << 32}
	}
	sequence := operation >> g.FesEmbeddedTapeSequenceShift
	if sequence <= uint64((len(request.Image)+511)/512) {
		return [4]uint64{uint64(g.FesEmbeddedTapePending), uint64(g.FesEmbeddedTapeTag)<<32 | uint64(min(int(sequence)*512, len(request.Image))), generation, sequence + 1}
	}
	return tapePublicationReply(request, generation)
}

func TestInitialTapePublicationFailuresRetainMemoryWithoutRetry(t *testing.T) {
	for _, mode := range []string{"before", "copied", "after", "copy-image", "copy-header", "copy-tail", "call-error", "tag", "status", "limit", "bytes", "generation", "gpo", "crc", "cancel", "reply-image", "reply-header", "reply-tail"} {
		t.Run(mode, func(t *testing.T) {
			scope, request := tapePublicationRequest(917)
			checks, calls := 0, 0
			var arena *initialTapeArena
			armed := false
			a, old := completedTapeArena(t, func() error {
				if !armed {
					return nil
				}
				checks++
				if mode == "before" && checks == 1 || mode == "copied" && checks == 2 || mode == "after" && checks == 3 {
					return errors.New("mapping lost")
				}
				if checks == 2 {
					switch mode {
					case "copy-image":
						arena.memory[0] ^= 1
					case "copy-header":
						arena.metadata[55] ^= 1
					case "copy-tail":
						arena.metadata[len(arena.metadata)-1] ^= 1
					}
				}
				return nil
			})
			arena, armed = a, true
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			caller := transferHashCaller(func(args [7]uint64) ([4]uint64, error) {
				calls++
				r := tapeStepReply(request, scope.Generation, args[1])
				if args[1]&255 == uint64(g.FesEmbeddedTapeAbort) {
					return r, nil
				}
				if r[0] == uint64(g.FesEmbeddedTapePending) && (mode == "gpo" || mode == "crc" || mode == "bytes" || mode == "generation" || mode == "after") {
					return r, nil
				}
				switch mode {
				case "call-error":
					return r, errors.New("uncertain SMC")
				case "tag":
					r[1] ^= 1 << 32
				case "status":
					r[0] = uint64(g.FesEmbeddedTapeRejected)
				case "limit":
					r[0] = uint64(g.FesEmbeddedTapeLimit)
				case "bytes":
					r[1]++
				case "generation":
					r[2]++
				case "gpo":
					r[3] ^= 1
				case "crc":
					r[3] ^= 1 << 32
				case "cancel":
					cancel()
				case "reply-image":
					a.memory[0] ^= 1
				case "reply-header":
					a.metadata[55] ^= 1
				case "reply-tail":
					a.metadata[len(a.metadata)-1] ^= 1
				}
				return r, nil
			})
			receipt, err := a.publishInitialTape(ctx, caller, scope, request)
			if err == nil || receipt != (computer.InitialTapeReceipt{}) || !a.failed {
				t.Fatal("uncertain publication completed", receipt, err)
			}
			if mode == "limit" && !errors.Is(err, computer.ErrLimit) {
				t.Fatal("deadline classification lost", err)
			}
			if mode == "before" || mode == "copied" || mode == "copy-image" || mode == "copy-header" || mode == "copy-tail" {
				if calls != 0 {
					t.Fatal("known failure reached firmware")
				}
			} else if calls < 1 || calls > 4 {
				t.Fatal("firmware call count", calls)
			}
			before, oldCalls, oldChecks := bytes.Clone(a.memory), calls, checks
			if _, err := a.publishInitialTape(context.Background(), caller, scope, request); err == nil || calls != oldCalls || checks != oldChecks {
				t.Fatal("retired publication replayed")
			}
			if _, err := a.program.Reserve([]byte{42}); err == nil || old.Release() == nil || !bytes.Equal(before, a.memory) {
				t.Fatal("uncertain memory released/overwritten")
			}
		})
	}
}

func TestInitialTapePublicationRejectsInvalidScopeAndSourceBeforeWriting(t *testing.T) {
	for _, mode := range []string{"owner", "generation", "reset", "master", "never", "caps", "build", "minor", "media", "crc", "run", "empty", "large", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			scope, request := tapePublicationRequest(917)
			a, _ := completedTapeArena(t, func() error { return nil })
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch mode {
			case "owner":
				scope.Owner = 0
			case "generation":
				scope.Generation = 0
			case "reset":
				scope.ResetMask = 15
			case "master":
				scope.MastersContained = false
			case "never":
				scope.NeverEnabled = true
			case "caps":
				scope.Capabilities.ControlMask = 1
			case "build":
				request.Identity.Build = [16]byte{}
			case "minor":
				request.Identity.Minor++
			case "media":
				request.Identity.Capabilities = 0
			case "crc":
				request.CRC32++
			case "run":
				request.GPO |= 1
			case "empty":
				request.Image = nil
			case "large":
				request.Image = make([]byte, 16376)
			case "cancel":
				cancel()
			}
			before := bytes.Clone(a.memory)
			calls := 0
			_, err := a.publishInitialTape(ctx, transferHashCaller(func([7]uint64) ([4]uint64, error) { calls++; return [4]uint64{}, nil }), scope, request)
			if err == nil || calls != 0 || !bytes.Equal(before, a.memory) || a.failed || !a.ready {
				t.Fatal("invalid request changed completed lease", err, calls)
			}
		})
	}
}

func TestInitialTapePublicationJoinsGoDescriptorToSecureCService(t *testing.T) {
	binaryPath := filepath.Join(t.TempDir(), "service")
	args := []string{"-std=c11", "-Wall", "-Wextra", "-Werror", "-fsanitize=undefined", "-fno-sanitize-recover=all", "-I../../firmware", "../../firmware/nano_tape.c", "../../firmware/nano_tape_service.c", "../../firmware/tests/nano_tape_service_test.c", "-o", binaryPath}
	if output, err := exec.Command("cc", args...).CombinedOutput(); err != nil {
		t.Fatalf("C fixture: %v\n%s", err, output)
	}
	for _, size := range []int{1, 512, 917, 16375} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			scope, request := tapePublicationRequest(size)
			a, _ := completedTapeArena(t, func() error { return nil })
			caller := transferHashCaller(tapetest.Caller(t, binaryPath, 29, func() ([]byte, []byte) { return a.metadata[:128], a.memory[:size] }))
			receipt, err := a.publishInitialTape(context.Background(), caller, scope, request)
			if err != nil || computer.ValidateInitialTapeReceipt(request, receipt) != nil || !a.ready || a.failed {
				t.Fatal(receipt, err)
			}
		})
	}
}

func TestInitialTapePendingCancellationIsOneAbortWithoutCompletionOrReplay(t *testing.T) {
	scope, request := tapePublicationRequest(917)
	a, _ := completedTapeArena(t, func() error { return nil })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := []uint64{}
	caller := transferHashCaller(func(args [7]uint64) ([4]uint64, error) {
		calls = append(calls, args[1])
		if len(calls) == 1 {
			cancel()
			return tapeStepReply(request, scope.Generation, args[1]), nil
		}
		return [4]uint64{uint64(g.FesEmbeddedTapeCancelled), uint64(g.FesEmbeddedTapeTag) << 32}, nil
	})
	receipt, err := a.publishInitialTape(ctx, caller, scope, request)
	if !errors.Is(err, context.Canceled) || receipt != (computer.InitialTapeReceipt{}) || !a.failed || a.ready || len(calls) != 2 || calls[1] != uint64(g.FesEmbeddedTapeAbort)|(1<<g.FesEmbeddedTapeSequenceShift) {
		t.Fatal(receipt, err, calls)
	}
	if _, err = a.publishInitialTape(context.Background(), caller, scope, request); err == nil || len(calls) != 2 {
		t.Fatal("cancelled lease replayed", err, calls)
	}
}

func TestInitialTapeRejectsProgressThatSkipsRepeatsOrClaimsFinalReceiptEarly(t *testing.T) {
	for _, fault := range []string{"sequence", "offset", "generation", "early-success", "past-finish"} {
		t.Run(fault, func(t *testing.T) {
			scope, request := tapePublicationRequest(917)
			a, _ := completedTapeArena(t, func() error { return nil })
			calls := 0
			_, err := a.publishInitialTape(context.Background(), transferHashCaller(func(args [7]uint64) ([4]uint64, error) {
				calls++
				r := tapeStepReply(request, scope.Generation, args[1])
				switch fault {
				case "sequence":
					r[3]++
				case "offset":
					r[1]++
				case "generation":
					r[2]++
				case "early-success":
					r = tapePublicationReply(request, scope.Generation)
				case "past-finish":
					r[0] = uint64(g.FesEmbeddedTapePending)
				}
				return r, nil
			}), scope, request)
			if err == nil || !a.failed || a.ready || calls < 1 || calls > 4 {
				t.Fatal("invalid progress accepted/replayed", err, calls)
			}
		})
	}
}
