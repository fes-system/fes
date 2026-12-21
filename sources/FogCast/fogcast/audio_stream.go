package fogcast

import (
	"context"
	"net/http"

	"github.com/fes-system/fes/sources/software/protocol"
)

type audioStreamTarget interface {
	OpenAudioStream(context.Context, protocol.AudioStreamOptions) (*http.Response, error)
}

// OpenAudioStream opens a read-only PCM, WAV, or FESA audio stream from
// targetName (or the active foreground/selected target when empty) without
// acquiring the lifecycle lock or a kit lease.
func (s *Service) OpenAudioStream(ctx context.Context, targetName string, opts protocol.AudioStreamOptions) (*http.Response, error) {
	opts = opts.Normalize()
	if err := opts.Validate(); err != nil {
		return nil, protocol.AudioStreamRequestError(err.Error())
	}
	client, err := s.resolveDisplayFrameClient(targetName)
	if err != nil {
		return nil, err
	}
	target, ok := client.(audioStreamTarget)
	if !ok {
		return nil, &protocol.APIError{Code: protocol.CodeUnsupportedOperation, Message: "audio capture is unsupported"}
	}
	resp, err := target.OpenAudioStream(ctx, opts)
	if err != nil {
		return nil, preserveCorePackageError(err)
	}
	return resp, nil
}
