// Package relay dials only the private project IPC endpoint.
package relay

import (
	"context"
	"errors"
	"github.com/Microsoft/go-winio"
	"net"
	"os"
	"strings"
)

func Dial(ctx context.Context, _, _ string) (net.Conn, error) {
	pipe := os.Getenv("CHICKEN_PIPE")
	if !strings.HasPrefix(pipe, `\\.\pipe\Chicken.Runner.`) {
		return nil, errors.New("no project relay")
	}
	return winio.DialPipeContext(ctx, pipe)
}
