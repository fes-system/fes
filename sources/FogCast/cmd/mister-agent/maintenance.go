package main

import (
	"os"
	"strings"

	"github.com/fes-system/fes/sources/software/internal/kitlease"
)

func maintenanceLeaseOptions(dependencies runDependencies) ([]kitlease.Option, error) {
	if dependencies.maintenanceFile == "" {
		return nil, nil
	}
	bootID, err := os.ReadFile(dependencies.maintenanceBootIDFile)
	if err != nil {
		return nil, err
	}
	options := []kitlease.Option{kitlease.WithMaintenanceFile(dependencies.maintenanceFile, dependencies.maintenanceLock, strings.TrimSpace(string(bootID)))}
	request, ok, err := parseSoftwareStartupRequest()
	if err != nil {
		return nil, err
	}
	if ok {
		options = append(options, kitlease.WithExpectedMaintenance(request.ClaimRequest, request.Credential))
	}
	return options, nil
}
