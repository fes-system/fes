package corecatalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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

func (c *RemoteClient) fetchBlobBytes(ctx context.Context, src Source, ref, wantSHA string, size int64) ([]byte, error) {
	if size < 1 {
		return nil, errors.New("catalog v2: blob size must be positive")
	}
	target, local, rel, err := resolveBlobTarget(src.ResolvedBaseURL(), ref)
	if err != nil {
		return nil, err
	}
	var data []byte
	if local {
		root, err := os.OpenRoot(target)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		if data, err = readRootBounded(root, rel, size); err != nil {
			return nil, err
		}
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return nil, err
		}
		resp, err := c.blobHTTPClient().Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("catalog v2: GET %s returned HTTP %d", target, resp.StatusCode)
		}
		if data, err = io.ReadAll(io.LimitReader(resp.Body, size+1)); err != nil {
			return nil, err
		}
	}
	if int64(len(data)) != size {
		return nil, fmt.Errorf("catalog v2: blob %s is %d bytes, want %d", ref, len(data), size)
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != wantSHA {
		return nil, fmt.Errorf("catalog v2: blob %s does not match its SHA-256", ref)
	}
	return data, nil
}
