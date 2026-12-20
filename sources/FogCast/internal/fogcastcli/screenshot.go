package fogcastcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"

	"github.com/fes-system/fes/sources/software/protocol"
)

const maxScreenshotBytes = protocol.MaxDisplayFrameBytes + (1 << 20)

type screenshotArgs struct {
	target  string
	opts    protocol.DisplayFrameOptions
	output  string
	toStdio bool
}

type screenshotResult struct {
	Output        string `json:"output"`
	Bytes         int    `json:"bytes"`
	Source        string `json:"source"`
	CaptureFormat string `json:"capture_format,omitempty"`
	PixelFormat   string `json:"pixel_format"`
	Width         uint32 `json:"width"`
	Height        uint32 `json:"height"`
	Sequence      uint32 `json:"sequence"`
	CoreID        string `json:"core_id,omitempty"`
	PackageID     string `json:"package_id,omitempty"`
	Generation    uint64 `json:"core_generation,omitempty"`
}

func parseScreenshotArgs(args []string) (screenshotArgs, error) {
	fs := flag.NewFlagSet("screenshot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	target := fs.String("target", "", "configured target name")
	source := fs.String("source", protocol.DisplayFrameSourceAuto, "capture source: auto, raw, or display")
	format := fs.String("format", protocol.DisplayFrameFormatPNG, "output format: png, jpeg, or raw")
	quality := fs.Int("quality", 0, "jpeg quality (1-100)")
	if err := fs.Parse(args); err != nil {
		return screenshotArgs{}, err
	}
	rest := fs.Args()
	if len(rest) > 1 {
		return screenshotArgs{}, errors.New("screenshot accepts at most one output path")
	}
	opts := protocol.DisplayFrameOptions{
		Source:  *source,
		Format:  *format,
		Quality: *quality,
	}.Normalize()
	if err := opts.Validate(); err != nil {
		return screenshotArgs{}, err
	}
	out := ""
	toStdio := false
	if len(rest) == 1 {
		out = rest[0]
		toStdio = out == "-"
	} else {
		switch opts.Format {
		case protocol.DisplayFrameFormatJPEG:
			out = "screenshot.jpg"
		case protocol.DisplayFrameFormatRaw:
			out = "screenshot.rgb"
		default:
			out = "screenshot.png"
		}
	}
	return screenshotArgs{
		target:  *target,
		opts:    opts,
		output:  out,
		toStdio: toStdio,
	}, nil
}

func screenshotCommandValid(args []string) bool {
	_, err := parseScreenshotArgs(args)
	return err == nil
}

func screenshotThroughHostAPI(ctx context.Context, origin string, args []string, stdout io.Writer, jsonOutput bool) commandResult {
	fail := func(err error) commandResult { return commandResult{err: err, exit: 1} }
	parsed, err := parseScreenshotArgs(args)
	if err != nil {
		return fail(&protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "display"})
	}
	if jsonOutput && parsed.toStdio {
		return fail(&protocol.APIError{Code: protocol.CodeBadRequest, Message: "cannot combine --json with stdout output '-'", Phase: "display"})
	}
	query := url.Values{}
	query.Set("source", parsed.opts.Source)
	query.Set("format", parsed.opts.Format)
	if parsed.opts.Quality > 0 {
		query.Set("quality", strconv.Itoa(parsed.opts.Quality))
	}
	if parsed.target != "" {
		query.Set("target", parsed.target)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v1/session/frame?"+query.Encode(), nil)
	if err != nil {
		return fail(err)
	}
	resp, err := hostMutationClient().Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		return fail(errors.New("FogCast screenshot request did not complete"))
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxScreenshotBytes+1))
	if err != nil {
		return fail(err)
	}
	if len(body) > maxScreenshotBytes {
		return fail(fmt.Errorf("screenshot response exceeds %d bytes", maxScreenshotBytes))
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fail(decodeHostAPIError(body))
	}
	meta := protocol.ParseDisplayFrameHeaders(resp.Header)
	if parsed.toStdio {
		if _, err := stdout.Write(body); err != nil {
			return fail(err)
		}
		return commandResult{exit: 0}
	}
	if err := os.WriteFile(parsed.output, body, 0o644); err != nil {
		return fail(err)
	}
	res := screenshotResult{
		Output:        parsed.output,
		Bytes:         len(body),
		Source:        meta.Source,
		CaptureFormat: meta.CaptureFormat,
		PixelFormat:   meta.PixelFormat,
		Width:         meta.Width,
		Height:        meta.Height,
		Sequence:      meta.Sequence,
		CoreID:        meta.CoreID,
		PackageID:     meta.PackageID,
		Generation:    meta.Generation,
	}
	return commandResult{
		jsonValue: res,
		human: func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "saved %s (%dx%d %s seq=%d bytes=%d)\n",
				res.Output, res.Width, res.Height, res.Source, res.Sequence, res.Bytes)
			return err
		},
		exit: 0,
	}
}
