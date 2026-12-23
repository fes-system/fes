package agent_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/internal/agent"

	"github.com/fes-system/fes/sources/software/internal/misterruntime"
	"github.com/fes-system/fes/sources/software/protocol"
)

type packageRuntime struct {
	fakeRuntime
	activation           misterruntime.CoreActivation
	attempted            bool
	packageErr           *protocol.APIError
	body                 string
	calls                int
	observationRemaining time.Duration
}

type confirmingPackageRuntime struct {
	packageRuntime
	idle           bool
	confirmCalls   int
	confirmContext context.Context
}

type inspectingPackageRuntime struct {
	fakeRuntime
	inspection protocol.CoreInspection
	inspectErr *protocol.APIError
	started    chan struct{}
	release    chan struct{}
	calls      int
}

func (r *inspectingPackageRuntime) InspectCore(ctx context.Context, size int64, body io.Reader) (protocol.CoreInspection, *protocol.APIError) {
	r.calls++
	data, err := io.ReadAll(body)
	if err != nil || int64(len(data)) != size {
		return protocol.CoreInspection{}, &protocol.APIError{Code: protocol.CodeInvalidArchive, Message: "bad package"}
	}
	if r.started != nil {
		close(r.started)
		select {
		case <-r.release:
		case <-ctx.Done():
			return protocol.CoreInspection{}, &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "cancelled"}
		}
	}
	return r.inspection, r.inspectErr
}

func (r *confirmingPackageRuntime) ConfirmIdle(ctx context.Context) bool {
	r.confirmCalls++
	r.confirmContext = ctx
	return r.idle
}

func (r *packageRuntime) LoadCoreOwned(_ context.Context, observation context.Context, _ context.Context, size int64, body io.Reader) (misterruntime.CoreActivation, bool, *protocol.APIError) {
	r.calls++
	if deadline, ok := observation.Deadline(); ok {
		r.observationRemaining = time.Until(deadline)
	}
	data, err := io.ReadAll(body)
	if err != nil || int64(len(data)) != size {
		return misterruntime.CoreActivation{}, false, &protocol.APIError{Code: protocol.CodeInvalidArchive, Message: "bad package"}
	}
	r.body = string(data)
	return r.activation, r.attempted, r.packageErr
}

func TestCorePackageUsesSeparateObservationBudget(t *testing.T) {
	runtime := &packageRuntime{fakeRuntime: fakeRuntime{health: protocol.Health{Ready: true}},
		packageErr: &protocol.APIError{Code: protocol.CodeInvalidArchive, Phase: "admission"}}
	coordinator := agent.New(runtime, 10*time.Millisecond, time.Second,
		agent.WithCoreLoadTimeout(100*time.Millisecond))
	_, _ = coordinator.LoadCore(context.Background(), 3, strings.NewReader("bad"))
	if runtime.calls != 1 || runtime.observationRemaining < 50*time.Millisecond ||
		runtime.observationRemaining > 100*time.Millisecond {
		t.Fatalf("core observation remaining = %s; want independent 100ms budget", runtime.observationRemaining)
	}
}

func activeGameStatus() protocol.Status {
	game, system, coreName := "game", protocol.SystemMegaDrive, "MegaDrive"
	return protocol.Status{State: protocol.StateActive, GameID: &game, System: &system, ExpectedCore: &coreName, ObservedCore: &coreName}
}

func TestCoordinatorInspectionPreservesActiveSession(t *testing.T) {
	active := activeGameStatus()
	runtime := &inspectingPackageRuntime{fakeRuntime: fakeRuntime{reconciled: active}, inspection: protocol.CoreInspection{
		PackageID: strings.Repeat("a", 64), Compatible: true,
	}}
	coordinator := agent.New(runtime, 0, 0)
	coordinator.Initialize(context.Background())

	inspection, apiErr := coordinator.InspectCore(context.Background(), 7, strings.NewReader("package"))
	after := coordinator.Status()
	if apiErr != nil || !inspection.Compatible || runtime.calls != 1 || after.State != active.State ||
		after.GameID == nil || *after.GameID != *active.GameID {
		t.Fatalf("inspection=%#v error=%#v calls=%d status=%#v", inspection, apiErr, runtime.calls, after)
	}
}

func TestCoordinatorInspectionSerializesWithTransitions(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	runtime := &inspectingPackageRuntime{started: started, release: release,
		inspection: protocol.CoreInspection{PackageID: strings.Repeat("a", 64), Compatible: true}}
	coordinator := agent.New(runtime, 0, 0)
	done := make(chan *protocol.APIError, 1)
	go func() {
		_, apiErr := coordinator.InspectCore(context.Background(), 7, strings.NewReader("package"))
		done <- apiErr
	}()
	<-started
	if _, apiErr := coordinator.Stop(context.Background()); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("overlapping stop error=%#v", apiErr)
	}
	close(release)
	if apiErr := <-done; apiErr != nil {
		t.Fatalf("inspection error=%#v", apiErr)
	}
}

type blockingStopInspectRuntime struct {
	inspectingPackageRuntime
	stopStarted chan struct{}
	stopRelease chan struct{}
}

func (r *blockingStopInspectRuntime) Stop(context.Context) (string, *protocol.APIError) {
	close(r.stopStarted)
	<-r.stopRelease
	return "idle", nil
}

func TestCoordinatorInspectionWaitsForBriefTransition(t *testing.T) {
	stopStarted := make(chan struct{})
	stopRelease := make(chan struct{})
	runtime := &blockingStopInspectRuntime{
		inspectingPackageRuntime: inspectingPackageRuntime{
			fakeRuntime: fakeRuntime{health: protocol.Health{Ready: true}, reconciled: activeGameStatus()},
			inspection:  protocol.CoreInspection{PackageID: strings.Repeat("a", 64), Compatible: true},
		},
		stopStarted: stopStarted,
		stopRelease: stopRelease,
	}
	coordinator := agent.New(runtime, 0, 0)
	coordinator.Initialize(context.Background())
	stopDone := make(chan *protocol.APIError, 1)
	go func() {
		_, apiErr := coordinator.Stop(context.Background())
		stopDone <- apiErr
	}()
	<-stopStarted
	inspDone := make(chan *protocol.APIError, 1)
	go func() {
		_, apiErr := coordinator.InspectCore(context.Background(), 7, strings.NewReader("package"))
		inspDone <- apiErr
	}()
	time.Sleep(30 * time.Millisecond)
	close(stopRelease)
	if apiErr := <-stopDone; apiErr != nil {
		t.Fatalf("stop error=%#v", apiErr)
	}
	if apiErr := <-inspDone; apiErr != nil || runtime.calls != 1 {
		t.Fatalf("inspection error=%#v calls=%d, want nil and 1", apiErr, runtime.calls)
	}
}

func TestCoordinatorInspectionRejectsUnsupportedRuntime(t *testing.T) {
	coordinator := agent.New(&fakeRuntime{}, 0, 0)
	_, apiErr := coordinator.InspectCore(context.Background(), 7, strings.NewReader("package"))
	if apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("inspection error=%#v", apiErr)
	}
}

func TestCoordinatorPreservesActiveSessionForPreMutationPackageFailure(t *testing.T) {
	runtime := &packageRuntime{fakeRuntime: fakeRuntime{reconciled: activeGameStatus()}, packageErr: &protocol.APIError{Code: protocol.CodeInvalidArchive, Message: "invalid", Phase: "admission"}}
	coordinator := agent.New(runtime, 0, 0)
	coordinator.Initialize(context.Background())
	before := coordinator.Status()
	status, apiErr := coordinator.LoadCore(context.Background(), 3, strings.NewReader("bad"))
	if apiErr == nil || runtime.calls != 1 || status.State != before.State || status.GameID == nil || *status.GameID != *before.GameID || status.LastError != nil {
		t.Fatalf("status=%#v err=%#v calls=%d", status, apiErr, runtime.calls)
	}
}

func TestCoordinatorPublishesCustomGenerationAndCapabilitiesAfterSuccess(t *testing.T) {
	runtime := &packageRuntime{fakeRuntime: fakeRuntime{health: protocol.Health{Ready: true}}, attempted: true,
		activation: misterruntime.CoreActivation{
			PackageID:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Descriptor: corepackage.Descriptor{Core: corepackage.Core{ID: "fes.pong"}, ABI: corepackage.Contract{ID: "fes.simple-game", Major: 1}, Build: corepackage.Build{ID: "0123456789abcdef0123456789abcdef"}},
			Generation: 7, ObservedCore: "fes.pong", Gamepad: true,
			ActiveInterfaces: []misterruntime.Protocol2Interface{{ID: "fes.gamepad", Major: 1}},
		},
	}
	coordinator := agent.New(runtime, 0, 0)
	status, apiErr := coordinator.LoadCore(context.Background(), 7, strings.NewReader("package"))
	if apiErr != nil || status.State != protocol.StateActive || !status.Development || status.CorePackage == nil {
		t.Fatalf("status=%#v err=%#v", status, apiErr)
	}
	if status.CorePackage.PackageID != runtime.activation.PackageID || status.CorePackage.CoreID != "fes.pong" || status.CorePackage.Generation != 7 ||
		!status.CorePackage.Gamepad || status.ObservedCore == nil || *status.ObservedCore != "fes.pong" {
		t.Fatalf("core package status=%#v", status.CorePackage)
	}
}

func TestCoordinatorPublishesPostMutationPackageFailureMetadata(t *testing.T) {
	runtime := &packageRuntime{attempted: true, packageErr: &protocol.APIError{
		Code: protocol.CodeMiSTerUnavailable, Message: "identity mismatch", Phase: "identity",
		Expected: "0123", Observed: "4567",
	}}
	coordinator := agent.New(runtime, 0, 0)
	status, apiErr := coordinator.LoadCore(context.Background(), 7, strings.NewReader("package"))
	if apiErr == nil || status.State != protocol.StateFailed || !status.Development || status.LastError == nil ||
		status.LastError.Phase != "identity" || status.LastError.Expected != "0123" || status.LastError.Observed != "4567" {
		t.Fatalf("status=%#v err=%#v", status, apiErr)
	}
}

func TestCoordinatorPublishesPostMutationPackageFailureOnlyAfterConfirmedIdle(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		t.Run(map[bool]string{false: "unconfirmed", true: "confirmed"}[confirmed], func(t *testing.T) {
			operation := context.WithValue(context.Background(), "scope", "operation")
			request := context.WithValue(context.Background(), "scope", "request")
			runtime := &confirmingPackageRuntime{idle: confirmed, packageRuntime: packageRuntime{
				attempted: true, packageErr: &protocol.APIError{
					Code: protocol.CodeUnrecognizedCore, Message: "identity mismatch", Phase: "identity",
					Expected: "0123", Observed: "4567",
				},
			}}
			coordinator := agent.New(runtime, 0, 0, agent.WithOperationContext(operation))
			status, apiErr := coordinator.LoadCore(request, 7, strings.NewReader("package"))
			if apiErr == nil || runtime.confirmCalls != 1 || status.LastError == nil ||
				status.LastError.Code != protocol.CodeUnrecognizedCore || status.LastError.Phase != "identity" ||
				status.LastError.Expected != "0123" || status.LastError.Observed != "4567" ||
				runtime.confirmContext.Value("scope") != "operation" {
				t.Fatalf("status=%#v err=%#v confirms=%d", status, apiErr, runtime.confirmCalls)
			}
			if confirmed && (status.State != protocol.StateIdle || status.Development) {
				t.Fatalf("confirmed idle status=%#v", status)
			}
			if !confirmed && (status.State != protocol.StateFailed || !status.Development) {
				t.Fatalf("unconfirmed failure status=%#v", status)
			}
		})
	}
}
