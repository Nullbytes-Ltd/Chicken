package deps

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/job"
)

// Request opens only the private Unix socket mounted on project containers.
func Request(ctx context.Context, raw string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://chicken/deps", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Chicken-URL", raw)
	client := http.Client{Timeout: 40 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", job.RelaySocket)
		},
	}}
	return client.Do(req)
}

func Download(ctx context.Context, raw string, w io.Writer) error {
	resp, err := Request(ctx, raw)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("download %s: %s", raw, b)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}
