//go:build tamago && arm64 && de25nano

// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"errors"

	"github.com/fes-system/fes/platform/embedded/tamago/agentapi"
	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
)

// Opt-in build-time linker flags (-X main.expectedAgentPort=<port>, etc.).
// When empty (the default), cmd/fpgaload starts no network listener, mDNS
// responder, or OTA HTTP handler. Dormant on shipped SD profiles alongside
// shared_network.go while de25nano.NetworkEnabled() is false.
var (
	expectedAgentPort                 string
	expectedAgentTargetID             string
	expectedAgentAllowUnauthenticated string
	expectedAgentMDNS                 string
	expectedAgentInstance             string
	expectedAgentHost                 string
	expectedAgentOTA                  string
	expectedAgentPackages             string
	expectedAgentControllable         string
)

func parseProgramAgentSpec() (agentapi.StartupSpec, bool, error) {
	return agentapi.ParseStartupFlags(agentapi.StartupFlags{
		Port:                 expectedAgentPort,
		TargetID:             expectedAgentTargetID,
		AllowUnauthenticated: expectedAgentAllowUnauthenticated,
		MDNS:                 expectedAgentMDNS,
		MDNSInstance:         expectedAgentInstance,
		MDNSHost:             expectedAgentHost,
		OTA:                  expectedAgentOTA,
		Packages:             expectedAgentPackages,
	})
}

func prepareProgramAgent(writable bool) error {
	if expectedAgentControllable != "" {
		if expectedAgentControllable != "1" {
			return errors.New("native agentapi controllable flag must be 1 when set")
		}
		if !de25nano.NetworkEnabled() || !tenfootSerialLinked || expectedSelectedPrograms != "1" || expectedTenfootSerial != "1" || expectedCompiledMenuProgram == "" {
			return errors.New("native agentapi controllable mode requires network-enabled paired Tenfoot")
		}
	}
	spec, enabled, err := parseProgramAgentSpec()
	if err != nil {
		return err
	}
	if !enabled {
		return nil
	}
	if !de25nano.NetworkEnabled() {
		return errors.New("native agentapi opt-in options require a network-enabled profile")
	}
	if !tenfootSerialLinked || expectedSelectedPrograms != "1" || expectedTenfootSerial != "1" || expectedCompiledMenuProgram == "" {
		return errors.New("native agentapi requires the owned paired-menu Tenfoot program")
	}
	if spec.OTA && !writable {
		return errors.New("native agentapi OTA endpoints require an explicit writable storage plan")
	}
	if spec.Packages && !writable {
		return errors.New("native agentapi package store requires an explicit writable storage plan")
	}
	return nil
}
