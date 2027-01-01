// SPDX-License-Identifier: GPL-3.0-or-later

package sshd

import (
	"sync"
	"time"
)

// applyDelay lets a command typed in an SSH session print its answer before a
// changed login closes that session.
const applyDelay = 250 * time.Millisecond

// StartFunc serves prov and returns the function that stops it. A nil stop
// without an error means that SSH cannot run here (no network or no hardware
// random numbers).
type StartFunc func(prov Provisioning) (stop func(), err error)

// Manager runs SSH whenever a login is saved, and follows changes to it.
type Manager struct {
	start StartFunc
	warn  func(error)
	delay time.Duration

	mu     sync.Mutex
	stop   func()
	gen    int // only the newest change is applied
	closed bool
}

// NewManager returns a stopped Manager. warn receives the errors of a delayed
// restart, which has no caller left to return them to.
func NewManager(start StartFunc, warn func(error)) *Manager {
	return &Manager{start: start, warn: warn, delay: applyDelay}
}

// Apply follows the saved login; nil means that none is saved. SSH that is off
// starts before Apply returns. SSH that is on changes a moment later.
func (m *Manager) Apply(prov *Provisioning) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.gen++
	if m.stop == nil {
		return m.startLocked(prov)
	}
	gen := m.gen
	time.AfterFunc(m.delay, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.closed || m.gen != gen {
			return
		}
		m.stopLocked()
		if err := m.startLocked(prov); err != nil && m.warn != nil {
			m.warn(err)
		}
	})
	return nil
}

// Close stops SSH for good.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.stopLocked()
}

func (m *Manager) startLocked(prov *Provisioning) error {
	if prov == nil {
		return nil
	}
	stop, err := m.start(*prov)
	if err != nil {
		return err
	}
	m.stop = stop
	return nil
}

func (m *Manager) stopLocked() {
	if m.stop != nil {
		m.stop()
		m.stop = nil
	}
}
