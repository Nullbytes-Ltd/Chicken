package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/Nullbytes-Ltd/Chicken/internal/build"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
	"github.com/Nullbytes-Ltd/Chicken/internal/sandbox"
)

const usage = `Chicken · distributed compilation for Linux

  chicken init                 create the host policy and credit ledger
  chicken status               show policy and current pool balance
  chicken build [-o FILE] [-workers local,https://host:7443] [TLS flags] FILE...
  chicken agent [-listen 127.0.0.1:7443] [TLS flags]

TLS flags: -ca CA.pem -cert ID.pem -key ID.key
List C/C++ sources and headers explicitly. For Rust, list the main file
first, then each independent library crate. Only the initiator links.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "chicken:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(usage)
		return nil
	}
	sub := args[0]
	flags := flag.NewFlagSet(sub, flag.ContinueOnError)
	var id remote.Identity
	var output, workers, listen string
	switch sub {
	case "agent", "build":
		flags.StringVar(&id.CA, "ca", "", "dedicated team CA certificate")
		flags.StringVar(&id.Cert, "cert", "", "TLS certificate")
		flags.StringVar(&id.Key, "key", "", "TLS private key")
		if sub == "agent" {
			flags.StringVar(&listen, "listen", "127.0.0.1:7443", "agent address")
		} else {
			flags.StringVar(&output, "o", "a.out", "executable path")
			flags.StringVar(&workers, "workers", "local", "comma-separated local or HTTPS lanes")
		}
	case "init", "status":
	default:
		return fmt.Errorf("unknown command %q, see chicken help", sub)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if sub != "build" && flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if runtime.GOOS != "linux" || os.Geteuid() <= 0 || os.Getuid() <= 0 {
		return errors.New("use a non-root Linux account with rootless Podman and cgroup v2")
	}
	home, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "chicken")
	if sub == "init" {
		if err = pool.Init(dir); err != nil {
			return err
		}
		fmt.Println("Created", filepath.Join(dir, "host.json"))
		return nil
	}
	p, err := pool.Open(dir)
	if err != nil {
		return err
	}
	if sub == "status" {
		spent, err := p.Spent()
		if err != nil {
			return err
		}
		v := p.Policy
		fmt.Printf("Policy %s\nSlots %d | CPU %dm | memory %d MiB | timeout %ds | allow busy %t\nCredits %d spent or reserved / %d total (%d available)\n", dir, v.Slots, v.CPU, v.Memory, v.Seconds, v.AllowBusy, spent, v.Credits, max(v.Credits-spent, 0))
		return nil
	}
	r, err := sandbox.Open(ctx, p.Policy)
	if err != nil {
		return err
	}
	local := build.Worker{Name: "local", Run: func(ctx context.Context, j job.Job) job.Result { return p.Run(ctx, j, r.Execute) }}
	if sub == "agent" {
		fmt.Fprintf(os.Stderr, "Chicken agent on %s | image %.12s | %d slots\n", listen, r.ID, p.Policy.Slots)
		return remote.Serve(ctx, listen, id, r.ID, p.Policy.Slots, local.Run)
	}
	var lanes []build.Worker
	for _, s := range strings.Split(workers, ",") {
		s = strings.TrimSpace(s)
		if s == "local" {
			lanes = append(lanes, local)
			continue
		}
		client, err := remote.Client(s, id, r.ID)
		if err != nil {
			return err
		}
		lanes = append(lanes, build.Worker{Name: s, Run: client})
	}
	return build.Build(ctx, flags.Args(), output, lanes, local, os.Stderr)
}
