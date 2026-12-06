package btagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const defaultSwitch2StorePath = "/var/lib/bluetooth/fes-switch2.json"

type switch2BondRecord struct {
	Address        string `json:"address"`
	AdapterAddress string `json:"adapter_address,omitempty"`
	AddressType    string `json:"address_type,omitempty"`
	Name           string `json:"name,omitempty"`
	ProductID      uint16 `json:"product_id,omitempty"`
}

type switch2Store struct {
	path string
}

func newSwitch2Store(path string) *switch2Store {
	if p := strings.TrimSpace(path); p != "" {
		return &switch2Store{path: p}
	}
	if env := strings.TrimSpace(os.Getenv("FES_BLUETOOTH_SWITCH2_STATE")); env != "" {
		return &switch2Store{path: env}
	}
	return &switch2Store{path: defaultSwitch2StorePath}
}

func (s *switch2Store) load() (map[string]switch2BondRecord, error) {
	out := map[string]switch2BondRecord{}
	if s == nil || s.path == "" {
		return out, nil
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return out, nil
		}
		return out, err
	}
	var list []switch2BondRecord
	if err := json.Unmarshal(data, &list); err != nil {
		return out, err
	}
	for _, rec := range list {
		addr := strings.ToUpper(strings.TrimSpace(rec.Address))
		if addr == "" {
			continue
		}
		rec.Address = addr
		if rec.Name == "" {
			rec.Name = switch2ProName
		}
		if rec.ProductID == 0 {
			rec.ProductID = switch2ProProductID
		}
		out[addr] = rec
	}
	return out, nil
}

func (s *switch2Store) save(records []switch2BondRecord) error {
	if s == nil || s.path == "" {
		return nil
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".fes-switch2-*.json")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}
