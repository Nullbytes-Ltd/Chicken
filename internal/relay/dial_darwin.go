package relay

import (
	"context"
	"net"
	"os"
	"path/filepath"
)

func Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", filepath.Join(os.Getenv("CHICKEN_SCRATCH"), "r"))
}
