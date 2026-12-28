package fogcast

import (
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestNormalizeSerial(t *testing.T) {
	t.Parallel()
	cfg, err := normalizeSerial(nil)
	if err != nil || cfg.Mode != "off" {
		t.Fatalf("nil normalize = %+v %v", cfg, err)
	}
	cfg, err = normalizeSerial(&fileSerial{Mode: "modem", ListenPort: 2323, TurboBaud: true})
	if err != nil || cfg.Mode != "modem" || cfg.ListenPort != 2323 || !cfg.TurboBaud {
		t.Fatalf("modem normalize = %+v %v", cfg, err)
	}
	cfg, err = normalizeSerial(&fileSerial{Mode: "tcp_client", Remote: " 127.0.0.1:2323 "})
	if err != nil || cfg.Mode != "tcp_client" || cfg.Remote != "127.0.0.1:2323" {
		t.Fatalf("tcp_client normalize = %+v %v", cfg, err)
	}
	cfg, err = normalizeSerial(&fileSerial{Mode: "tcp_listen", ListenPort: 5000})
	if err != nil || cfg.Mode != "tcp_listen" || cfg.ListenPort != 5000 {
		t.Fatalf("tcp_listen normalize = %+v %v", cfg, err)
	}
	if _, err := normalizeSerial(&fileSerial{Mode: "tcp_client", Remote: "bad"}); err == nil {
		t.Fatal("expected invalid tcp_client remote to fail")
	}
	if _, err := normalizeSerial(&fileSerial{Mode: "tcp_listen"}); err == nil {
		t.Fatal("expected tcp_listen without port to fail")
	}
}

func TestServiceSerialSettingsAndLaunchBinding(t *testing.T) {
	t.Parallel()
	svc := &Service{}
	if got := svc.SerialSettings(); got.Mode != "off" {
		t.Fatalf("default = %+v", got)
	}
	binding := &protocol.LibraryMachineBinding{GameID: "doom"}
	svc.prepareLaunchSerial(binding)
	if binding.Serial != nil {
		t.Fatalf("off mode should omit binding.Serial, got %+v", binding.Serial)
	}

	if _, err := svc.SetSerialSettings(protocol.SerialSettings{Mode: "tcp_client"}); err == nil {
		t.Fatal("expected invalid settings update to fail")
	}
	updated, err := svc.SetSerialSettings(protocol.SerialSettings{Mode: "modem", ListenPort: 2323, TurboBaud: true})
	if err != nil || updated.Mode != "modem" || updated.ListenPort != 2323 || !updated.TurboBaud {
		t.Fatalf("SetSerialSettings = %+v %v", updated, err)
	}
	svc.prepareLaunchSerial(binding)
	if binding.Serial == nil || *binding.Serial != updated {
		t.Fatalf("binding.Serial = %+v, want %+v", binding.Serial, updated)
	}
}
