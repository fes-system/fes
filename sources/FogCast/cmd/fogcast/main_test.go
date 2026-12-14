package main

import (
	"context"
	"io"
	"testing"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/fogcast"
	"github.com/fes-system/fes/sources/software/internal/fogcastcli"
	"github.com/fes-system/fes/sources/software/protocol"
)

type mainFakeService struct {
	closed bool
}

func (*mainFakeService) Scan(context.Context) (catalog.ScanReport, error) {
	return catalog.ScanReport{}, nil
}
func (*mainFakeService) Games(context.Context) ([]catalog.Game, error) { return nil, nil }
func (*mainFakeService) Search(context.Context, string) ([]catalog.Game, error) {
	return nil, nil
}
func (*mainFakeService) Health(context.Context) (protocol.Health, error) {
	return protocol.Health{}, nil
}
func (f *mainFakeService) Close() error { f.closed = true; return nil }

func TestRunForwardsContextArgumentsAndInjectedOpen(t *testing.T) {
	ctx := context.WithValue(context.Background(), struct{}{}, "sentinel")
	service := &mainFakeService{}
	opened := false
	exit := run(ctx, []string{"games"}, io.Discard, io.Discard, func(openCtx context.Context, _ fogcast.Paths) (fogcastcli.Service, error) {
		opened = true
		if openCtx != ctx {
			t.Fatal("run replaced caller context")
		}
		return service, nil
	})
	if exit != 0 || !opened || !service.closed {
		t.Fatalf("exit=%d opened=%v closed=%v", exit, opened, service.closed)
	}
}
