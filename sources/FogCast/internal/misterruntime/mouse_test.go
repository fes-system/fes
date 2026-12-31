package misterruntime

import (
	"context"
	"testing"
)

func TestMouseRequestIdentityAndNoRetry(t *testing.T) {
	r := computerResponse(t)
	id := r.ActivePackage.PackageID
	fixture := newSequenceSocketFixture(t, []string{responseLine(t, r) + "\n"})
	if _, err := NewClient(fixture.path).SendMouseRelative(context.Background(), id, 7, -32768, 32767, 3); err != nil {
		t.Fatal(err)
	}
	req := fixture.wait(t)
	want := `{"protocol":2,"operation":"send_mouse_relative","package_id":"` + id + `","expected_generation":7,"dx":-32768,"dy":32767,"buttons":3}`
	if len(req) != 1 || req[0] != want {
		t.Fatalf("%q", req)
	}
	stale := newSequenceSocketFixture(t, []string{responseLine(t, r) + "\n"})
	if _, err := NewClient(stale.path).SendMouseRelative(context.Background(), id, 8, 1, 1, 0); err != errInvalidRuntimeResponse {
		t.Fatalf("stale %v", err)
	}
	if len(stale.wait(t)) != 1 {
		t.Fatal("replayed")
	}
	client := NewClient("/not/opened")
	for _, v := range []struct {
		id string
		g  uint64
		b  uint8
	}{{id, 0, 0}, {id, 7, 4}, {"bad", 7, 0}} {
		if _, err := client.SendMouseRelative(context.Background(), v.id, v.g, 0, 0, v.b); err != errInvalidRuntimeRequest {
			t.Fatal(err)
		}
	}
}

// The runtime answers every report with its full status. The same bytes are
// decoded once, but each caller still checks them against its own request.
func TestRepeatedReplyIsDecodedOnce(t *testing.T) {
	ctx := context.Background()
	r := computerResponse(t)
	id := r.ActivePackage.PackageID
	same := responseLine(t, r) + "\n"
	next := *r.Generation + 1
	r.Generation = &next
	replaced := responseLine(t, r) + "\n"
	malformed := same[:len(same)-2] + "\n"
	fixture := newSequenceSocketFixture(t, []string{same, same, same, malformed, same, replaced, replaced})
	client := NewClient(fixture.path)

	first, err := client.SendMouseRelative(ctx, id, next-1, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	status, err := client.Protocol2Status(ctx)
	if err != nil || status.ActivePackage != first.ActivePackage {
		t.Fatalf("an equal reply was decoded again: %v", err)
	}
	if _, err := client.SendMouseRelative(ctx, id, next, 1, 0, 0); err != errInvalidRuntimeResponse {
		t.Fatalf("a repeated reply passed for another generation: %v", err)
	}
	if _, err := client.SendMouseRelative(ctx, id, next-1, 1, 0, 0); err != errInvalidRuntimeResponse {
		t.Fatalf("malformed reply: %v", err)
	}
	if _, err := client.SendMouseRelative(ctx, id, next-1, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := client.SendMouseRelative(ctx, id, next-1, 1, 0, 0); err != errInvalidRuntimeResponse {
		t.Fatalf("a changed reply was taken for the last one: %v", err)
	}
	if _, err := client.SendMouseRelative(ctx, id, next, 1, 0, 0); err != nil {
		t.Fatal(err)
	}
	fixture.wait(t)
}
