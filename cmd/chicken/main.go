package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Nullbytes-Ltd/Chicken/internal/build"
	"github.com/Nullbytes-Ltd/Chicken/internal/deps"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
	"github.com/Nullbytes-Ltd/Chicken/internal/sandbox"
)

const usage = `Chicken · distributed compilation for Linux and Windows

  chicken init                 create the host policy and credit ledger
  chicken status               show policy and current pool balance
  chicken platforms            list installed target images
  chicken capabilities         probe the selected sandbox and list supported operations
  chicken build [-o FILE] [-workers local,https://host:7443] [TLS flags] FILE...
  chicken build [-release] [-target NAME] [-o FILE] [DIRECTORY | MANIFEST]
  chicken cargo [-package NAME] [-features LIST] [-lib | -target BIN] [DIRECTORY]
  chicken cmake [-D NAME=value] [-target NAME] [DIRECTORY]
  chicken agent [-listen 127.0.0.1:7443] [TLS flags]

TLS flags: -ca CA.pem -cert ID.pem -key ID.key
Build and agent targets: -platform native|NAME (see make platforms)
Project downloads: -offline (cache only) or -refresh (ignore cached copies)
Without files, build detects Cargo.toml or CMakeLists.txt in the current
directory. Pass options before paths. Only the initiator links.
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
	var opts job.Options
	var offline, refresh bool
	var output, workers, listen, platform string
	switch sub {
	case "capabilities":
		flags.StringVar(&platform, "platform", "native", "target platform name")
	case "agent", "build", job.Cargo, job.CMake:
		flags.StringVar(&platform, "platform", "native", "target platform image name")
		flags.StringVar(&id.CA, "ca", "", "dedicated team CA certificate")
		flags.StringVar(&id.Cert, "cert", "", "TLS certificate")
		flags.StringVar(&id.Key, "key", "", "TLS private key")
		if sub == "agent" {
			flags.StringVar(&listen, "listen", "127.0.0.1:7443", "agent address")
		} else {
			flags.StringVar(&output, "o", "a.out", "artifact path")
			flags.BoolVar(&offline, "offline", false, "use only cached project dependencies")
			flags.BoolVar(&refresh, "refresh", false, "download fresh project dependencies")
			flags.StringVar(&workers, "workers", "local", "comma-separated local or HTTPS lanes")
			flags.StringVar(&opts.Target, "target", "", "Cargo binary or CMake target")
			flags.BoolVar(&opts.Release, "release", false, "use the release profile")
			if sub != job.CMake {
				flags.StringVar(&opts.Package, "package", "", "Cargo workspace package")
				flags.StringVar(&opts.Features, "features", "", "comma-separated Cargo features")
				flags.BoolVar(&opts.Library, "lib", false, "build the Cargo library")
			}
			if sub != job.Cargo {
				flags.Func("D", "CMake cache entry NAME=value (repeatable)", func(s string) error { opts.Defines = append(opts.Defines, s); return nil })
			}
		}
	case "init", "status", "platforms":
	default:
		return fmt.Errorf("unknown command %q, see chicken help", sub)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if (sub == "agent" || sub == "init" || sub == "status" || sub == "platforms" || sub == "capabilities") && flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if !sandbox.SupportedAccount() {
		return errors.New("use a non-elevated Windows account or a non-root Linux account")
	}
	if sub == "platforms" {
		names, err := sandbox.Installed(ctx)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			return errors.New("no Chicken images installed, run make image first")
		}
		for _, name := range names {
			fmt.Println(name)
		}
		return nil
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
		fmt.Printf("Isolation %s\n", v.Mode)
		fmt.Printf("Policy %s\nSlots %d | CPU %dm | memory %d MiB | timeout %ds | allow busy %t\nCredits %d spent or reserved / %d total (%d available)\n", dir, v.Slots, v.CPU, v.Memory, v.Seconds, v.AllowBusy, spent, v.Credits, max(v.Credits-spent, 0))
		return nil
	}
	r, err := sandbox.OpenFor(ctx, p.Policy, platform)
	if err != nil {
		return err
	}
	offer := r.Capabilities()
	if sub == "capabilities" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(offer)
	}
	var services sandbox.Services
	local := build.Worker{Name: "local", Run: func(ctx context.Context, j job.Job) job.Result {
		if err := offer.Check(offer.Image, j.Kind); err != nil {
			return job.Result{Error: err.Error()}
		}
		return p.Run(ctx, j, func(ctx context.Context, slot int, j job.Job) ([]byte, error) {
			return r.Execute(ctx, slot, j, services)
		})
	}}
	if sub == "agent" {
		fmt.Fprintf(os.Stderr, "Chicken agent on %s | %s | %s strict | toolchain %.12s | %d slots\n", listen, platform, offer.Backend, offer.Image, p.Policy.Slots)
		return remote.Serve(ctx, listen, id, offer, p.Policy.Slots, local.Run)
	}
	var lanes []build.Worker
	for _, s := range strings.Split(workers, ",") {
		s = strings.TrimSpace(s)
		if s == "local" {
			lanes = append(lanes, local)
			continue
		}
		client, err := remote.Client(s, id, offer.Image)
		if err != nil {
			return err
		}
		lanes = append(lanes, build.Worker{Name: s, Run: client})
	}
	kind, root, err := build.Discover(sub, flags.Args())
	if err != nil {
		return err
	}
	if kind != "" {
		opts.Jobs = len(lanes)
		j, err := build.Snapshot(kind, root, output, opts, id.CA, id.Cert, id.Key)
		if err != nil {
			return err
		}
		relay, report := build.Dispatch(lanes, os.Stderr)
		services.Relay = relay
		dir, err := os.UserCacheDir()
		if err != nil {
			return err
		}
		cache, err := deps.Open(filepath.Join(dir, "chicken", "downloads-v1"), offline, refresh)
		if err != nil {
			return err
		}
		defer cache.Close()
		services.Dependencies = cache
		defer report()
		return build.Project(ctx, j, output, local, os.Stderr)
	}
	if offline || refresh || opts.Release || opts.Library || opts.Features != "" || opts.Package != "" || opts.Target != "" || len(opts.Defines) > 0 {
		return errors.New("project options require a Cargo or CMake project")
	}
	return build.Build(ctx, flags.Args(), output, lanes, local, os.Stderr)
}
