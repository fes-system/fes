package sharemount

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/hirochachacha/go-smb2"
)

// A call the server refused for want of credits is made again, for a while,
// on the same session; another answer is final.
func TestCallShortOfCreditsIsMadeAgain(t *testing.T) {
	wait, limit := creditWait, creditWaitLimit
	creditWait, creditWaitLimit = time.Microsecond, 100*time.Microsecond
	defer func() { creditWait, creditWaitLimit = wait, limit }()
	refused := &smb2.ResponseError{Code: 0xC000000D}
	missing := &smb2.ResponseError{Code: 0xC0000034}
	conn, server := net.Pipe()
	defer server.Close()
	defer conn.Close()
	for _, c := range []struct {
		name    string
		answers []error // the last one repeats
		want    error
		calls   int
	}{
		{"goes through later", []error{refused, refused, nil}, nil, 3},
		{"never goes through", []error{refused}, refused, 8},
		{"another refusal", []error{missing}, missing, 1},
	} {
		tree := &smbTree{mnt: &smb2.Share{}, conn: conn, gen: 1}
		calls := 0
		err := tree.do(context.Background(), func(*smb2.Share, net.Conn) error {
			calls++
			return c.answers[min(calls, len(c.answers))-1]
		})
		if !errors.Is(err, c.want) || calls != c.calls || tree.gen != 1 || tree.mnt == nil {
			t.Errorf("%s: %v after %d calls, want %v after %d", c.name, err, calls, c.want, c.calls)
		}
	}
}
