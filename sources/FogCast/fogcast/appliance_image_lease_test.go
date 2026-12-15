package fogcast

import (
	"context"
	"errors"
	"testing"
)

type grantClient struct {
	applianceImageClient
	held     bool
	released int
}

func (c *grantClient) HasKitGrant() bool { return c.held }
func (c *grantClient) ReleaseKitGrant(context.Context) (bool, error) {
	c.released++
	c.held = false
	return false, nil
}

func TestTransientKitGrantIsReleasedAfterTheChange(t *testing.T) {
	s := &Service{}
	c := &grantClient{}
	failed := errors.New("stage failed")
	if err := s.withTransientKitGrant(c, func() error { c.held = true; return failed }); !errors.Is(err, failed) {
		t.Fatalf("err = %v", err)
	}
	if c.released != 1 || c.held {
		t.Fatalf("a grant the stage claimed was kept: released=%d held=%v", c.released, c.held)
	}
	// A grant held before (a running session's) stays held.
	c.held = true
	if err := s.withTransientKitGrant(c, func() error { return nil }); err != nil || c.released != 1 || !c.held {
		t.Fatalf("session grant released: %v released=%d held=%v", err, c.released, c.held)
	}
}

func TestTransientKitGrantStaysWithAGameLaunchedDuringTheChange(t *testing.T) {
	s := &Service{plays: map[string]targetPlay{}}
	c := &grantClient{}
	err := s.withTransientKitGrant(c, func() error {
		c.held = true
		// A launch during the upload adopts the grant and records its play.
		s.executionMu.Lock()
		s.plays["kit"] = targetPlay{gameID: "game"}
		s.executionMu.Unlock()
		return nil
	})
	if err != nil || c.released != 0 || !c.held {
		t.Fatalf("running game's grant released: %v released=%d held=%v", err, c.released, c.held)
	}
}
