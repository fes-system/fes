package kitsoftware

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/appliance/software"
)

// ActivationReady checks the host only while the engine accepts a software
// transition. An ordinary host exit still restarts that host alone.
func (c *ProcessController) ActivationReady(ctx context.Context, id string) error {
	c.mu.Lock()
	if c.active != id || c.prepared == nil || c.prepared.id != id {
		c.mu.Unlock()
		return errors.New("activation host does not belong to the prepared release")
	}
	prepared := c.prepared
	host := c.host
	hostPlan := c.hostPlan
	probeURL := c.activationHostURL
	probeClient := c.activationHostClient
	if host == nil || hostPlan == nil || host.role != roleHost {
		c.mu.Unlock()
		return errors.New("activation host is not the selected supervised executable")
	}
	before, err := processIdentity(host)
	c.mu.Unlock()
	if err != nil {
		// A host exit must not make the engine restart the whole group.
		return fmt.Errorf("activation host is unavailable: %v", err)
	}
	// Release c.mu before disk and HTTP I/O: the host health route queries the
	// agent, which reads /v1/kit/software on this supervisor.
	root, err := prepared.verify(ctx)
	if err != nil {
		return err
	}
	executable := filepath.Join(root, hostExecutable)
	if host.path != executable || hostPlan.path != executable {
		return errors.New("activation host is not the selected supervised executable")
	}
	file, err := os.Open(filepath.Join(root, "manifest.json"))
	if err != nil {
		return err
	}
	manifest, readErr := software.DecodeManifest(file)
	err = errors.Join(readErr, file.Close())
	if err != nil {
		return err
	}
	revision := manifest.Provenance["fogcast"]
	if revision == "" {
		return errors.New("activation host revision is not recorded in the release")
	}
	if probeURL == "" {
		probeURL = "http://127.0.0.1:8787/api/v1/health"
	}
	if probeClient == nil {
		probeClient = http.DefaultClient
	}
	if err := probeActivationHost(ctx, probeClient, probeURL, revision); err != nil {
		return err
	}
	c.mu.Lock()
	unchanged := c.active == id && c.prepared == prepared && c.host == host
	var after ServiceProcessIdentity
	if unchanged {
		after, err = processIdentity(host)
	}
	c.mu.Unlock()
	if !unchanged || err != nil || !sameProcessIdentity(before, after) {
		return errors.New("activation host identity changed during readiness")
	}
	return nil
}

func probeActivationHost(ctx context.Context, client *http.Client, url, revision string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("activation host returned HTTP %d", response.StatusCode)
	}
	return validateActivationHostHealth(response.Body, revision)
}

func validateActivationHostHealth(reader io.Reader, revision string) error {
	var health struct {
		Host struct {
			Revision string `json:"revision"`
		} `json:"host"`
	}
	decoder := json.NewDecoder(io.LimitReader(reader, 64<<10))
	if err := decoder.Decode(&health); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("activation host health has trailing data")
	}
	if revision == "" || health.Host.Revision != revision {
		return errors.New("activation host revision differs from the selected release")
	}
	// Target readiness can remain false until software maintenance is released.
	// A serving host proves its catalog opened; requiring target readiness here
	// would wait on the operation whose completion this probe decides.
	return nil
}
