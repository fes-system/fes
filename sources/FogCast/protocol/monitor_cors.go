// SPDX-License-Identifier: GPL-3.0-or-later

package protocol

import (
	"net/http"
	"strings"
)

const (
	monitorCORSAllowMethods = "GET, OPTIONS"
	monitorCORSAllowHeaders = "Authorization"
	monitorCORSMaxAge       = "600"
	monitorCORSVary         = "Origin, Access-Control-Request-Method, Access-Control-Request-Headers"
)

var monitorCORSExposeHeaders = strings.Join([]string{
	DisplayFrameSourceHeader,
	DisplayFrameWidthHeader,
	DisplayFrameHeightHeader,
	DisplayFramePixelFormatHeader,
	DisplayFrameSequenceHeader,
	DisplayFrameCaptureFormatHeader,
	DisplayFrameCoreIDHeader,
	DisplayFramePackageIDHeader,
	DisplayFrameGenerationHeader,
	AudioStreamSourceHeader,
	AudioStreamSampleRateHeader,
	AudioStreamChannelsHeader,
	AudioStreamSampleFormatHeader,
	AudioStreamSequenceHeader,
}, ", ")

// WrapReadOnlyMonitorCORS enables CORS preflight and response headers on the
// read-only target-agent monitoring routes used by direct browser-to-kit views.
func WrapReadOnlyMonitorCORS(next http.Handler) http.Handler {
	return WrapMonitorCORSPaths(
		next,
		"/v1/status",
		"/v1/display/frame",
		"/v1/display/stream",
		"/v1/audio/stream",
	)
}

// WrapMonitorCORSPaths enables CORS preflight (OPTIONS -> 204 without auth)
// and exposes the X-FES-* display/audio metadata headers for exact route paths.
// It mutates headers directly without wrapping http.ResponseWriter so callers
// retain http.Flusher, http.ResponseController, and http.Hijacker support.
func WrapMonitorCORSPaths(next http.Handler, paths ...string) http.Handler {
	allowed := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		allowed[p] = struct{}{}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := allowed[r.URL.Path]; !ok {
			next.ServeHTTP(w, r)
			return
		}
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Expose-Headers", monitorCORSExposeHeaders)
		if r.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", monitorCORSAllowMethods)
			h.Set("Access-Control-Allow-Headers", monitorCORSAllowHeaders)
			h.Set("Access-Control-Max-Age", monitorCORSMaxAge)
			h.Set("Vary", monitorCORSVary)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
