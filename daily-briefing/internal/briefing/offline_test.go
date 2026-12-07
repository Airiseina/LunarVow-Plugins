package briefing

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"testing"
)

// All tests must remain offline, even when a new regression fixture forgets its URL rewrite.
func TestMain(m *testing.M) {
	tr := http.DefaultTransport.(*http.Transport)
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		ip := net.ParseIP(host)
		if err != nil || (host != "localhost" && (ip == nil || !ip.IsLoopback())) {
			return nil, errors.New("offline tests forbid non-loopback network")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	os.Exit(m.Run())
}
