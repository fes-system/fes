package corecatalog

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
)

func testChannelKey(t *testing.T, root ed25519.PrivateKey, sourceID, channel string, serial int64, key ed25519.PublicKey) ([]byte, string) {
	t.Helper()
	raw := []byte(fmt.Sprintf(`{"format":"fes-catalog-channel-key","version":1,"source_id":%q,"channel":%q,"serial":%d,"public_key_hex":%q,"issued_at":"2026-12-07T14:00:00Z"}`,
		sourceID, channel, serial, hex.EncodeToString(key)))
	sig, err := SignChannelKey(raw, root)
	if err != nil {
		t.Fatal(err)
	}
	return raw, sig
}

func mustKey(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv
}

func TestVerifyChannelKey(t *testing.T) {
	rootPub, rootPriv := mustKey(t)
	nightlyPub, _ := mustKey(t)
	raw, sig := testChannelKey(t, rootPriv, "org.example", "nightly", 1, nightlyPub)

	ck, err := VerifyChannelKey(raw, sig, rootPub, "org.example", "nightly")
	if err != nil || !bytes.Equal(ck.PublicKey(), nightlyPub) || ck.Serial != 1 {
		t.Fatalf("VerifyChannelKey = %+v, %v", ck, err)
	}
	if _, err := VerifyChannelKey(raw, sig, rootPub, "org.example", "stable"); err == nil {
		t.Fatal("a nightly channel key must not certify stable")
	}
	if _, err := VerifyChannelKey(raw, sig, rootPub, "org.other", "nightly"); err == nil {
		t.Fatal("a channel key must not certify another source")
	}
	otherPub, _ := mustKey(t)
	if _, err := VerifyChannelKey(raw, sig, otherPub, "org.example", "nightly"); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("wrong root = %v, want ErrSignatureInvalid", err)
	}
	tampered := bytes.Replace(raw, []byte(`"serial":1`), []byte(`"serial":9`), 1)
	if _, err := VerifyChannelKey(tampered, sig, rootPub, "org.example", "nightly"); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("tampered certificate = %v, want ErrSignatureInvalid", err)
	}
	selfRaw, selfSig := testChannelKey(t, rootPriv, "org.example", "nightly", 1, rootPub)
	if _, err := VerifyChannelKey(selfRaw, selfSig, rootPub, "org.example", "nightly"); err == nil {
		t.Fatal("the root key must not certify itself as a channel key")
	}
	for _, bad := range []string{
		`{"format":"fes-catalog-channel-key","version":2,"source_id":"org.example","channel":"nightly","serial":1,"public_key_hex":"` + hex.EncodeToString(nightlyPub) + `","issued_at":"2026-12-07T14:00:00Z"}`,
		`{"format":"fes-catalog-channel-key","version":1,"source_id":"org.example","channel":"nightly","serial":0,"public_key_hex":"` + hex.EncodeToString(nightlyPub) + `","issued_at":"2026-12-07T14:00:00Z"}`,
		`{"format":"fes-catalog-channel-key","version":1,"source_id":"org.example","channel":"nightly","serial":1,"public_key_hex":"` + hex.EncodeToString(nightlyPub) + `","issued_at":"2026-12-07T14:00:00Z","extra":1}`,
		`{"format":"fes-catalog-channel-key","version":1,"source_id":"org.example","channel":"daily","serial":1,"public_key_hex":"` + hex.EncodeToString(nightlyPub) + `","issued_at":"2026-12-07T14:00:00Z"}`,
	} {
		if _, err := SignChannelKey([]byte(bad), rootPriv); err == nil {
			t.Fatalf("SignChannelKey accepted %s", bad)
		}
	}
}

type delegatedServer struct {
	mu                          sync.Mutex
	index, indexSig, cert, csig []byte
}

func (d *delegatedServer) set(index []byte, indexSig string, cert []byte, certSig string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.index, d.indexSig, d.cert, d.csig = index, []byte(indexSig), cert, []byte(certSig)
}

func (d *delegatedServer) handler(offline *atomic.Bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if offline.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		body := map[string][]byte{
			"/index.json": d.index, "/index.json.sig": d.indexSig,
			"/" + ChannelKeyFile: d.cert, "/" + ChannelKeySigFile: d.csig,
		}[r.URL.Path]
		if body == nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}
}

func TestFetchIndexDelegatedChannel(t *testing.T) {
	rootPub, rootPriv := mustKey(t)
	nightlyPub, nightlyPriv := mustKey(t)
	stableRaw, _ := sampleIndexV2JSON(t)
	nightlyRaw := bytes.Replace(stableRaw, []byte(`"channel": "stable"`), []byte(`"channel": "nightly"`), 1)
	signed := func(raw []byte, priv ed25519.PrivateKey) string {
		sig, err := SignIndexV2(raw, priv)
		if err != nil {
			t.Fatal(err)
		}
		return sig
	}

	var offline atomic.Bool
	ds := &delegatedServer{}
	srv := httptest.NewTLSServer(ds.handler(&offline))
	defer srv.Close()
	client := &RemoteClient{HTTPClient: srv.Client(), CacheDir: t.TempDir()}
	src := Source{ID: "official", BaseURL: srv.URL, Channel: "nightly", PublicKey: rootPub, DelegatedChannels: []string{"nightly"}}
	stableSrc := src
	stableSrc.Channel = "stable"
	cert1, cert1Sig := testChannelKey(t, rootPriv, "official", "nightly", 1, nightlyPub)

	// A nightly index signed by the certified nightly key is accepted.
	ds.set(nightlyRaw, signed(nightlyRaw, nightlyPriv), cert1, cert1Sig)
	if idx, fromCache, err := client.FetchIndex(context.Background(), src); err != nil || fromCache || idx.Channel != "nightly" {
		t.Fatalf("delegated FetchIndex = %v, fromCache=%v", err, fromCache)
	}

	// The nightly key cannot sign stable, even with its certificate beside it.
	ds.set(stableRaw, signed(stableRaw, nightlyPriv), cert1, cert1Sig)
	if _, _, err := client.FetchIndex(context.Background(), stableSrc); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("stable signed by nightly key = %v, want ErrSignatureInvalid", err)
	}

	// The root key itself does not sign a delegated channel.
	ds.set(nightlyRaw, signed(nightlyRaw, rootPriv), cert1, cert1Sig)
	if _, _, err := client.FetchIndex(context.Background(), src); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("root-signed nightly = %v, want ErrSignatureInvalid", err)
	}

	// A certificate for another channel does not certify nightly.
	stableCert, stableCertSig := testChannelKey(t, rootPriv, "official", "stable", 5, nightlyPub)
	ds.set(nightlyRaw, signed(nightlyRaw, nightlyPriv), stableCert, stableCertSig)
	if _, _, err := client.FetchIndex(context.Background(), src); err == nil {
		t.Fatal("expected a stable certificate to be refused for nightly")
	}

	// A missing certificate is a fetch failure: only the verified cache is used,
	// and with no cache the fetch fails.
	ds.set(nightlyRaw, signed(nightlyRaw, nightlyPriv), nil, "")
	if _, fromCache, err := client.FetchIndex(context.Background(), src); err != nil || !fromCache {
		t.Fatalf("missing certificate = %v, fromCache=%v; want the verified cache", err, fromCache)
	}
	fresh := &RemoteClient{HTTPClient: srv.Client(), CacheDir: t.TempDir()}
	if _, _, err := fresh.FetchIndex(context.Background(), src); err == nil {
		t.Fatal("expected a delegated channel without a certificate or cache to fail")
	}
	offline.Store(true)
	if idx, fromCache, err := client.FetchIndex(context.Background(), src); err != nil || !fromCache || idx.Channel != "nightly" {
		t.Fatalf("offline delegated cache = %v, fromCache=%v", err, fromCache)
	}
	offline.Store(false)

	// Rotation: serial 2 with a new key is accepted, after which serial 1 is refused.
	rotatedPub, rotatedPriv := mustKey(t)
	cert2, cert2Sig := testChannelKey(t, rootPriv, "official", "nightly", 2, rotatedPub)
	ds.set(nightlyRaw, signed(nightlyRaw, rotatedPriv), cert2, cert2Sig)
	if _, _, err := client.FetchIndex(context.Background(), src); err != nil {
		t.Fatalf("rotated FetchIndex = %v", err)
	}
	ds.set(nightlyRaw, signed(nightlyRaw, nightlyPriv), cert1, cert1Sig)
	if _, _, err := client.FetchIndex(context.Background(), src); err == nil {
		t.Fatal("expected a retired channel key serial to be refused")
	}
}

func TestDefaultOfficialSourceDelegatesNightlyOnly(t *testing.T) {
	src := DefaultOfficialSource("stable")
	if !slices.Equal(src.DelegatedChannels, []string{"nightly"}) {
		t.Fatalf("DelegatedChannels = %v", src.DelegatedChannels)
	}
	for ch, want := range map[string]bool{"stable": false, "experimental": false, "nightly": true} {
		if got := src.Delegates(ch); got != want {
			t.Fatalf("Delegates(%q) = %v, want %v", ch, got, want)
		}
	}
}
