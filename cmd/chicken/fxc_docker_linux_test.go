//go:build !fxc_runner

package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
)

// Only test/docker-fxc.sh sets these roles. Never load Windows runner keys.
func TestFXCDockerTransport(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := remote.Identity{CA: "/tls/ca.pem", Cert: "/tls/cert.pem", Key: "/tls/key.pem"}
	marker := fxcMarker("docker-transport")
	switch os.Getenv("CHICKEN_DOCKER_ROLE") {
	case "worker":
		if err := smokeWorker(ctx, ":7443", id, marker); err != nil {
			t.Fatal(err)
		}
	case "initiator":
		r := smokeClient(t, ctx, "worker:7443", id, marker)
		if r.Error != "" || r.Credits != 4 || len(r.Data) == 0 {
			t.Fatal("container transfer failed", r.Error)
		}
	default:
		t.Skip("requires the isolated Docker transport test")
	}
}
