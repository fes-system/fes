// SPDX-License-Identifier: GPL-3.0-or-later
package appcore

import (
	"sync/atomic"
)

const (
	// MediaOp values matching fes_appcore.h.
	MediaOpRead  uint32 = 1
	MediaOpWrite uint32 = 2
	MediaOpFlush uint32 = 3

	// MediaRingCapacity matches FES_MEDIA_RING_CAPACITY in fes_appcore.h.
	MediaRingCapacity = 16
	// MediaRingSize is the exact byte size of fes_media_ring_t (0x400).
	MediaRingSize = 0x400
)

// MediaReq matches fes_media_req_t (32 bytes).
type MediaReq struct {
	Unit            uint32
	Op              uint32
	LBAOrOffset     uint64
	Len             uint32
	SharedBufOffset uint32
	Tag             uint64
}

// MediaResp matches fes_media_resp_t (16 bytes).
type MediaResp struct {
	Tag              uint64
	Status           int32
	BytesTransferred uint32
}

// MediaRing is the pointer-free fixed-offset SPSC media ring matching
// fes_media_ring_t in fes_appcore.h.
type MediaRing struct {
	ReqHead  atomic.Uint64                   // 0x00 (App Core producer)
	_        [7]uint64                       // 0x08
	ReqTail  atomic.Uint64                   // 0x40 (Core 0 consumer)
	_        [7]uint64                       // 0x48
	RespHead atomic.Uint64                   // 0x80 (Core 0 producer)
	_        [7]uint64                       // 0x88
	RespTail atomic.Uint64                   // 0xc0 (App Core consumer)
	_        [7]uint64                       // 0xc8
	Reqs     [MediaRingCapacity]MediaReq     // 0x100 (512 bytes)
	Resps    [MediaRingCapacity]MediaResp    // 0x300 (256 bytes)
}

// TrySubmit enqueues a media request from the App Core side.
func (r *MediaRing) TrySubmit(req MediaReq, sharedBytes uint64) bool {
	if uint64(req.SharedBufOffset) > sharedBytes || uint64(req.Len) > sharedBytes-uint64(req.SharedBufOffset) {
		return false
	}
	head := r.ReqHead.Load()
	tail := r.ReqTail.Load()
	if head-tail >= MediaRingCapacity {
		return false
	}
	r.Reqs[head%MediaRingCapacity] = req
	r.ReqHead.Store(head + 1)
	return true
}

// TryPoll dequeues a completed media response on the App Core side.
func (r *MediaRing) TryPoll() (MediaResp, bool) {
	tail := r.RespTail.Load()
	head := r.RespHead.Load()
	if tail == head {
		return MediaResp{}, false
	}
	resp := r.Resps[tail%MediaRingCapacity]
	r.RespTail.Store(tail + 1)
	return resp, true
}

// Service drains pending requests on Core 0, validating buffer bounds against
// sharedBytes before invoking handler, and posts responses.
func (r *MediaRing) Service(sharedBytes uint64, handler func(MediaReq) MediaResp) int {
	handled := 0
	for {
		tail := r.ReqTail.Load()
		head := r.ReqHead.Load()
		if tail == head {
			return handled
		}
		req := r.Reqs[tail%MediaRingCapacity]
		r.ReqTail.Store(tail + 1)
		var resp MediaResp
		if uint64(req.SharedBufOffset) > sharedBytes || uint64(req.Len) > sharedBytes-uint64(req.SharedBufOffset) {
			resp = MediaResp{Tag: req.Tag, Status: -22}
		} else if handler != nil {
			resp = handler(req)
			resp.Tag = req.Tag
		} else {
			resp = MediaResp{Tag: req.Tag, Status: -1}
		}
		rhead := r.RespHead.Load()
		if rhead-r.RespTail.Load() < MediaRingCapacity {
			r.Resps[rhead%MediaRingCapacity] = resp
			r.RespHead.Store(rhead + 1)
		}
		handled++
	}
}
