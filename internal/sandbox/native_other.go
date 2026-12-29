//go:build !darwin && !windows

package sandbox

import (
	"context"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"os"
	"runtime"
)

func SupportedAccount() bool                          { return runtime.GOOS == "linux" && os.Getuid() > 0 && os.Geteuid() > 0 }
func Installed(ctx context.Context) ([]string, error) { return podmanInstalled(ctx) }
func openNative(ctx context.Context, p pool.Policy, platform string) (Backend, error) {
	return openPodman(ctx, p, platform)
}
