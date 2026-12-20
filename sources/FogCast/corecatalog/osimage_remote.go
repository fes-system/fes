package corecatalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"sort"
	"time"
)

// OSImagesFor returns idx's os_images entries for platform, newest first:
// by published_at, then by id.
func OSImagesFor(idx IndexV2, platform string) []OSImageV2 {
	var out []OSImageV2
	for _, img := range idx.OSImages {
		if img.Platform == platform {
			out = append(out, img)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return OSImageNewer(out[i], out[j]) })
	return out
}

// OSImageNewer reports whether a was published after b.
func OSImageNewer(a, b OSImageV2) bool {
	ta, errA := time.Parse(time.RFC3339, a.PublishedAt)
	tb, errB := time.Parse(time.RFC3339, b.PublishedAt)
	if errA == nil && errB == nil && !ta.Equal(tb) {
		return ta.After(tb)
	}
	return a.ID > b.ID
}

// FetchOSImageDescriptor downloads entry's descriptor into memory, checks it
// against the entry's SHA-256 and size, decodes it and matches it to entry.
func (c *RemoteClient) FetchOSImageDescriptor(ctx context.Context, src Source, entry OSImageV2) (OSImageDescriptor, error) {
	if entry.Size > MaxOSImageDescriptor {
		return OSImageDescriptor{}, errors.New("catalog v2: OS image descriptor is too large")
	}
	raw, err := c.fetchBlobBytes(ctx, src, entry.URL, entry.SHA256, entry.Size)
	if err != nil {
		return OSImageDescriptor{}, err
	}
	d, err := DecodeOSImageDescriptor(raw)
	if err == nil {
		err = d.MatchesEntry(entry)
	}
	return d, err
}

// FetchOSImagePayload downloads d's payload into memory and checks its
// SHA-256 and size. It is for payloads small enough to hold in memory, such
// as a dual-boot FIT; limit bounds the size accepted.
func (c *RemoteClient) FetchOSImagePayload(ctx context.Context, src Source, d OSImageDescriptor, limit int64) ([]byte, error) {
	if d.Payload.Size > limit {
		return nil, fmt.Errorf("catalog v2: OS image payload of %d bytes exceeds %d", d.Payload.Size, limit)
	}
	return c.fetchBlobBytes(ctx, src, d.Payload.URL, d.Payload.SHA256, d.Payload.Size)
}

// OpenOSImagePayload streams d's payload, for images too large to hold in
// memory. The reader checks the SHA-256 when the last of Payload.Size bytes
// is read and, on a mismatch, fails that read without returning its bytes, so
// a consumer that reads exactly the payload's size (an upload with a fixed
// Content-Length) never receives a complete image.
func (c *RemoteClient) OpenOSImagePayload(ctx context.Context, src Source, d OSImageDescriptor) (io.ReadCloser, error) {
	return c.openVerifiedBlob(ctx, src, d.Payload.URL, d.Payload.SHA256, d.Payload.Size)
}

// FetchVerifiedBlob streams a catalog blob into memory without touching local
// temporary files, enforcing exact byte count and SHA-256 verification before
// returning the bytes.
func (c *RemoteClient) FetchVerifiedBlob(ctx context.Context, src Source, ref, wantSHA string, size int64, onProgress func(downloaded, total int64)) ([]byte, error) {
	r, err := c.openVerifiedBlob(ctx, src, ref, wantSHA, size)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	if onProgress != nil {
		onProgress(0, size)
	}
	var buf bytes.Buffer
	if size > 0 && size <= 64<<20 {
		buf.Grow(int(size))
	}
	var chunk [32 << 10]byte
	var downloaded int64
	for {
		n, readErr := r.Read(chunk[:])
		if n > 0 {
			buf.Write(chunk[:n])
			downloaded += int64(n)
			if onProgress != nil {
				onProgress(downloaded, size)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	return buf.Bytes(), nil
}

func (c *RemoteClient) fetchBlobBytes(ctx context.Context, src Source, ref, wantSHA string, size int64) ([]byte, error) {
	r, err := c.openVerifiedBlob(ctx, src, ref, wantSHA, size)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(r)
}

func (c *RemoteClient) openVerifiedBlob(ctx context.Context, src Source, ref, wantSHA string, size int64) (io.ReadCloser, error) {
	if size < 1 {
		return nil, errors.New("catalog v2: blob size must be positive")
	}
	target, local, rel, err := resolveBlobTarget(src.ResolvedBaseURL(), ref)
	if err != nil {
		return nil, err
	}
	var body io.ReadCloser
	if local {
		root, err := os.OpenRoot(target)
		if err != nil {
			return nil, err
		}
		f, err := root.Open(rel)
		root.Close()
		if err != nil {
			return nil, err
		}
		body = f
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.blobHTTPClient().Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("catalog v2: GET %s returned HTTP %d", target, resp.StatusCode)
		}
		body = resp.Body
	}
	return &verifiedBlob{body: body, ref: ref, want: wantSHA, size: size, hash: sha256.New()}, nil
}

// verifiedBlob passes through exactly size bytes and checks their digest on
// the read that completes them.
type verifiedBlob struct {
	body io.ReadCloser
	ref  string
	want string
	size int64
	read int64
	hash hash.Hash
	err  error
}

func (b *verifiedBlob) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if b.read == b.size {
		// One more byte would make the blob too long.
		var one [1]byte
		if n, _ := io.ReadFull(b.body, one[:]); n > 0 {
			b.err = fmt.Errorf("catalog v2: blob %s is longer than %d bytes", b.ref, b.size)
			return 0, b.err
		}
		b.err = io.EOF
		return 0, io.EOF
	}
	if rest := b.size - b.read; int64(len(p)) > rest {
		p = p[:rest]
	}
	n, err := b.body.Read(p)
	b.hash.Write(p[:n])
	b.read += int64(n)
	if b.read == b.size {
		if hex.EncodeToString(b.hash.Sum(nil)) != b.want {
			// Withhold the final bytes too, so no consumer can count the
			// blob as complete.
			b.err = fmt.Errorf("catalog v2: blob %s does not match its SHA-256", b.ref)
			return 0, b.err
		}
		return n, nil
	}
	if err == io.EOF {
		b.err = fmt.Errorf("catalog v2: blob %s is %d bytes, want %d", b.ref, b.read, b.size)
		return n, b.err
	}
	return n, err
}

func (b *verifiedBlob) Close() error { return b.body.Close() }

// FetchFirmwareArchive downloads a firmware entry's archive (ADR 0014),
// checked against the entry's size and digest.
func (c *RemoteClient) FetchFirmwareArchive(ctx context.Context, src Source, entry FirmwareV2) ([]byte, error) {
	if entry.Size > MaxFirmwareArchive {
		return nil, errors.New("catalog v2: firmware archive is too large")
	}
	return c.fetchBlobBytes(ctx, src, entry.URL, entry.SHA256, entry.Size)
}

// FetchStarterGameArchive downloads a starter game entry's archive,
// checked against the entry's size and digest.
func (c *RemoteClient) FetchStarterGameArchive(ctx context.Context, src Source, entry StarterGameV2) ([]byte, error) {
	if entry.Size > MaxStarterGameArchive {
		return nil, errors.New("catalog v2: starter game archive is too large")
	}
	return c.fetchBlobBytes(ctx, src, entry.URL, entry.SHA256, entry.Size)
}
