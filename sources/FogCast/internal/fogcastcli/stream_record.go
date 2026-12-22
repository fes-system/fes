package fogcastcli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const maxStreamErrorBytes = 64 << 10

type streamRecordArgs struct {
	target   string
	opts     protocol.AVStreamOptions
	duration time.Duration
	output   string
	toStdio  bool
}

type streamRecordResult struct {
	Output     string `json:"output"`
	Target     string `json:"target,omitempty"`
	Source     string `json:"source"`
	Format     string `json:"format"`
	FPS        int    `json:"fps"`
	Bytes      int64  `json:"bytes"`
	DurationMS int64  `json:"duration_ms"`
}

func parseStreamRecordArgs(args []string) (streamRecordArgs, error) {
	fs := flag.NewFlagSet("stream-record", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	target := fs.String("target", "", "configured target name")
	source := fs.String("source", protocol.DisplayFrameSourceAuto, "capture source: auto, raw, or display")
	format := fs.String("format", protocol.AVStreamFormatMKV, "output container format: mkv")
	fps := fs.Int("fps", 0, "target video frame rate (1-30)")
	quality := fs.Int("quality", 0, "jpeg quality (1-100)")
	duration := fs.Duration("duration", 0, "recording duration (0 means until EOF or interrupt)")
	if err := fs.Parse(args); err != nil {
		return streamRecordArgs{}, err
	}
	if *duration < 0 {
		return streamRecordArgs{}, errors.New("duration must not be negative")
	}
	rest := fs.Args()
	if len(rest) > 1 {
		return streamRecordArgs{}, errors.New("stream-record accepts at most one output path")
	}
	opts := protocol.AVStreamOptions{
		Source:  *source,
		Format:  *format,
		FPS:     *fps,
		Quality: *quality,
	}.Normalize()
	if err := opts.Validate(); err != nil {
		return streamRecordArgs{}, err
	}
	out := "capture.mkv"
	toStdio := false
	if len(rest) == 1 {
		out = rest[0]
		toStdio = out == "-"
	}
	return streamRecordArgs{
		target:   *target,
		opts:     opts,
		duration: *duration,
		output:   out,
		toStdio:  toStdio,
	}, nil
}

func streamRecordCommandValid(args []string) bool {
	_, err := parseStreamRecordArgs(args)
	return err == nil
}

func streamRecordHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 0,
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: (&net.Dialer{
				Timeout: 10 * time.Second,
			}).DialContext,
			ResponseHeaderTimeout: 15 * time.Second,
		},
	}
}

func streamRecordThroughHostAPI(ctx context.Context, origin string, args []string, stdout io.Writer, jsonOutput bool) commandResult {
	fail := func(err error) commandResult { return commandResult{err: err, exit: 1} }
	parsed, err := parseStreamRecordArgs(args)
	if err != nil {
		return fail(&protocol.APIError{Code: protocol.CodeBadRequest, Message: err.Error(), Phase: "display"})
	}
	if jsonOutput && parsed.toStdio {
		return fail(&protocol.APIError{Code: protocol.CodeBadRequest, Message: "cannot combine --json with stdout output '-'", Phase: "display"})
	}
	query := url.Values{}
	query.Set("source", parsed.opts.Source)
	query.Set("format", parsed.opts.Format)
	query.Set("fps", strconv.Itoa(parsed.opts.FPS))
	query.Set("quality", strconv.Itoa(parsed.opts.Quality))
	if parsed.target != "" {
		query.Set("target", parsed.target)
	}
	reqCtx := ctx
	var cancel context.CancelFunc
	if parsed.duration > 0 {
		reqCtx, cancel = context.WithTimeout(ctx, parsed.duration)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, origin+"/api/v1/session/av/stream?"+query.Encode(), nil)
	if err != nil {
		return fail(err)
	}
	start := time.Now()
	resp, err := streamRecordHTTPClient().Do(req)
	if err != nil {
		if reqCtx.Err() != nil {
			return fail(reqCtx.Err())
		}
		return fail(errors.New("FogCast stream-record request did not complete"))
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxStreamErrorBytes+1))
		if readErr != nil {
			return fail(readErr)
		}
		return fail(decodeHostAPIError(body))
	}

	var dst io.Writer = stdout
	var outFile *os.File
	if !parsed.toStdio {
		outFile, err = os.OpenFile(parsed.output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			return fail(err)
		}
		dst = outFile
	}
	written, copyErr := io.Copy(dst, resp.Body)
	var closeErr error
	if outFile != nil {
		closeErr = outFile.Close()
	}
	stopByDuration := parsed.duration > 0 && errors.Is(reqCtx.Err(), context.DeadlineExceeded) && errors.Is(copyErr, context.DeadlineExceeded)
	stopByCancel := errors.Is(ctx.Err(), context.Canceled) && errors.Is(copyErr, context.Canceled)
	if copyErr != nil && !stopByDuration && !stopByCancel {
		if outFile != nil && written == 0 {
			_ = os.Remove(parsed.output)
		}
		return fail(copyErr)
	}
	if (stopByDuration || stopByCancel) && written == 0 {
		if outFile != nil {
			_ = os.Remove(parsed.output)
		}
		return fail(copyErr)
	}
	if closeErr != nil {
		return fail(closeErr)
	}
	if parsed.toStdio {
		return commandResult{exit: 0}
	}
	res := streamRecordResult{
		Output:     parsed.output,
		Target:     parsed.target,
		Source:     parsed.opts.Source,
		Format:     parsed.opts.Format,
		FPS:        parsed.opts.FPS,
		Bytes:      written,
		DurationMS: time.Since(start).Milliseconds(),
	}
	return commandResult{
		jsonValue: res,
		human: func(w io.Writer) error {
			_, err := fmt.Fprintf(w, "recorded %s (%s %s fps=%d bytes=%d duration_ms=%d)\n",
				res.Output, res.Source, res.Format, res.FPS, res.Bytes, res.DurationMS)
			return err
		},
		exit: 0,
	}
}
