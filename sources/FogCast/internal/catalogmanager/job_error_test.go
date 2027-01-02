package catalogmanager

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

// The status line shows the start of a job's error, so the reason must not
// come after an address wider than the screen.
func TestPlayerErrorStartsWithTheReason(t *testing.T) {
	address := "https://catalog.example.com/v2/nightly/blobs/" + strings.Repeat("0123456789abcdef", 4)
	noAnswer := &url.Error{Op: "Get", URL: address, Err: errors.New("dial tcp: no route to host")}
	for _, c := range []struct {
		err  error
		want string
	}{
		{noAnswer, "dial tcp: no route to host"},
		{fmt.Errorf("video part: %w", noAnswer), "video part: dial tcp: no route to host"},
		{errors.New("disk full"), "disk full"},
	} {
		if got := playerError(c.err); got != c.want {
			t.Errorf("%q, want %q", got, c.want)
		}
	}
}
