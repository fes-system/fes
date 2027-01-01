// SPDX-License-Identifier: GPL-3.0-or-later

package network

import "github.com/soypat/lneto/tcp"

// lossRecovery drops segments that arrive in TIME-WAIT while the last
// acknowledgement still waits to be sent. lneto panics on them before
// soypat/lneto#212, whose version needs a newer go-net, Go and tamago.
type lossRecovery struct {
	tcp.RTO
	conn *tcp.Handler
}

func newLossRecovery(conn *tcp.Conn) *lossRecovery {
	return &lossRecovery{conn: conn.InternalHandler()}
}

func (r *lossRecovery) PreRx(seg tcp.Segment, now int64) tcp.RxDirective {
	if r.conn.State() == tcp.StateTimeWait {
		return tcp.RxDirective{}
	}
	return r.RTO.PreRx(seg, now)
}
