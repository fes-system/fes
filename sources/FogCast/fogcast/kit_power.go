package fogcast

import (
	"context"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

// kitPowerClient restarts or shuts down the target. Both claim the kit lease
// and need an idle kit.
type kitPowerClient interface {
	RebootKit(context.Context) error
	ShutDownKit(context.Context) error
}

// KitPowerTimeout bounds one restart or shutdown request. The agent answers
// before it stops anything.
const KitPowerTimeout = 30 * time.Second

// RestartKit restarts an idle kit.
func (s *Service) RestartKit(ctx context.Context) error {
	return s.kitPower(ctx, kitPowerClient.RebootKit)
}

// ShutDownKit shuts an idle kit down. It stays halted until its power is
// switched off and on.
func (s *Service) ShutDownKit(ctx context.Context) error {
	return s.kitPower(ctx, kitPowerClient.ShutDownKit)
}

func (s *Service) kitPower(parent context.Context, request func(kitPowerClient, context.Context) error) error {
	ctx, cancel := serviceTimeout(parent, KitPowerTimeout)
	defer cancel()
	client, err := s.kitSoftwareClient(ctx)
	if err != nil {
		return err
	}
	power, ok := client.(kitPowerClient)
	if !ok {
		return canonicalError(protocol.CodeUnsupportedOperation, nil)
	}
	if err := request(power, ctx); err != nil {
		return canonicalRemoteError(err, protocol.CodeMiSTerUnavailable)
	}
	return nil
}
