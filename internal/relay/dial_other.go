//go:build !darwin && !windows

package relay

import (
	"context"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"net"
)

func Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", job.RelaySocket)
}
