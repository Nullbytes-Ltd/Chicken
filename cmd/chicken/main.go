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
	"time"

	"github.com/Nullbytes-Ltd/Chicken/internal/build"
	"github.com/Nullbytes-Ltd/Chicken/internal/deps"
	"github.com/Nullbytes-Ltd/Chicken/internal/job"
	"github.com/Nullbytes-Ltd/Chicken/internal/pool"
	"github.com/Nullbytes-Ltd/Chicken/internal/remote"
	"github.com/Nullbytes-Ltd/Chicken/internal/sandbox"
)

const usage = `Chicken · distributed compilation for Linux, Windows and macOS

  chicken init                 create the host policy and credit ledger
  chicken trust -accept-best-effort-limits | -revoke   macOS owner only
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
Use -require-native-nul for Windows projects that need the real device.
Windows signed filters: agent -allow-nul-filter NAME and project
-nul-filter NAME=https://host:7443 (repeatable, with TLS flags).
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
	var offline, refresh, accept, revoke bool
	var output, workers, listen, platform string
	var filters []string
	addFilter := func(s string) error {
		if len(filters) >= 16 || s == "" {
			return errors.New("expected up to 16 named NUL filters")
		}
		filters = append(filters, s)
		return nil
	}
	switch sub {
	case "trust":
		flags.BoolVar(&accept, "accept-best-effort-limits", false, "approve Trusted builds and agent jobs on this Mac with sampled resource limits and best-effort process cleanup")
		flags.BoolVar(&revoke, "revoke", false, "withdraw approval and return to Strict mode")
	case "capabilities":
		flags.StringVar(&platform, "platform", "native", "target platform name")
	case "agent", "build", job.Cargo, job.CMake:
		flags.StringVar(&platform, "platform", "native", "target platform image name")
		flags.StringVar(&id.CA, "ca", "", "dedicated team CA certificate")
		flags.StringVar(&id.Cert, "cert", "", "TLS certificate")
		flags.StringVar(&id.Key, "key", "", "TLS private key")
		if sub == "agent" {
			flags.StringVar(&listen, "listen", "127.0.0.1:7443", "agent address")
			flags.Func("allow-nul-filter", "approve a registered signed Windows filter and its argument template (repeatable)", addFilter)
		} else {
			flags.Func("nul-filter", "route one registered signed Windows filter to NAME=https://host:port (repeatable)", addFilter)
			flags.StringVar(&output, "o", "a.out", "artifact path")
			flags.BoolVar(&offline, "offline", false, "use only cached project dependencies")
			flags.BoolVar(&refresh, "refresh", false, "download fresh project dependencies")
			flags.StringVar(&workers, "workers", "local", "comma-separated local or HTTPS lanes")
			flags.StringVar(&opts.Target, "target", "", "Cargo binary or CMake target")
			flags.BoolVar(&opts.Release, "release", false, "use the release profile")
			flags.BoolVar(&opts.RequireNativeNUL, "require-native-nul", false, "require native NUL access in the initiating Windows LPAC job")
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
	if (sub == "trust" || sub == "agent" || sub == "init" || sub == "status" || sub == "platforms" || sub == "capabilities") && flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if !sandbox.SupportedAccount() {
		return errors.New("use a non-elevated Windows account or a non-root Linux or macOS account")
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
	if sub == "trust" {
		if accept == revoke {
			return errors.New("choose -revoke or -accept-best-effort-limits. Trusted permits local builds and authenticated agent jobs without hard tree-wide CPU, memory, or process limits")
		}
		if err := pool.SetTrusted(dir, accept); err != nil {
			return err
		}
		if accept {
			fmt.Println("Approved Trusted mode for this account and host policy. CPU, memory and process-group controls are best effort.")
		} else {
			fmt.Println("Revoked Trusted approval. Strict mode is active.")
		}
		return nil
	}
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
	if sub == "capabilities" {
		offer, err := sandbox.Inspect(ctx, p.Policy, platform)
		if err != nil {
			return err
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(offer)
	}
	if p.Policy.Mode == "trusted" {
		fmt.Fprintln(os.Stderr, "Chicken Trusted mode | best-effort resource limits and process cleanup")
		guarded, cancel := context.WithCancelCause(ctx)
		defer cancel(nil)
		ctx = guarded
		go func() {
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-guarded.Done():
					return
				case <-ticker.C:
					if err := p.Policy.Validate(); err != nil {
						cancel(err)
						return
					}
				}
			}
		}()
	}
	r, err := sandbox.OpenFor(ctx, p.Policy, platform)
	if err != nil {
		return err
	}
	var services sandbox.Services
	if len(filters) != 0 {
		registered, ok := r.(interface {
			ConfigureFilter(string, bool) (string, error)
		})
		if !ok {
			return errors.New("signed NUL filters require Windows LPAC")
		}
		seen := map[string]bool{}
		for _, spec := range filters {
			name, addr, route := strings.Cut(spec, "=")
			if seen[name] || route != (sub != "agent") || route && addr == "" {
				return errors.New("expected a unique filter NAME on the agent or NAME=https://host:port for a project")
			}
			seen[name] = true
			kind, err := registered.ConfigureFilter(name, sub == "agent")
			if err != nil {
				return err
			}
			if route {
				client, err := remote.FilterClient(addr, id, r.Capabilities().Image, p.Policy, kind)
				if err != nil {
					return err
				}
				if services.Filters == nil {
					services.Filters = make(map[string]remote.Runner)
				}
				services.Filters[kind] = func(ctx context.Context, j job.Job) job.Result {
					result := client(ctx, j)
					fmt.Fprintf(os.Stderr, "filter %s on %s | %d credits\n", name, addr, result.Credits)
					return result
				}
			}
		}
	}
	offer := r.Capabilities()
	local := build.Worker{Name: "local", Run: func(ctx context.Context, j job.Job) job.Result {
		if err := offer.CheckFor(p.Policy.Mode, offer.Image, j.Kind); err != nil {
			return job.Result{Error: err.Error()}
		}
		return p.Run(ctx, j, func(ctx context.Context, slot int, j job.Job) ([]byte, error) {
			return r.Execute(ctx, slot, j, services)
		})
	}}
	if sub == "agent" {
		fmt.Fprintf(os.Stderr, "Chicken agent on %s | %s | %s %s | toolchain %.12s | %d slots\n", listen, platform, offer.Backend, offer.Mode, offer.Image, p.Policy.Slots)
		return remote.Serve(ctx, listen, id, offer, p.Policy, local.Run)
	}
	var lanes []build.Worker
	for _, s := range strings.Split(workers, ",") {
		s = strings.TrimSpace(s)
		if s == "local" {
			lanes = append(lanes, local)
			continue
		}
		client, err := remote.ClientFor(s, id, offer.Image, p.Policy)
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
		if opts.RequireNativeNUL {
			if err := offer.CheckNativeNUL(); err != nil {
				return err
			}
		}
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
	if offline || refresh || len(filters) != 0 || opts.RequireNativeNUL || opts.Release || opts.Library || opts.Features != "" || opts.Package != "" || opts.Target != "" || len(opts.Defines) > 0 {
		return errors.New("project options require a Cargo or CMake project")
	}
	return build.Build(ctx, flags.Args(), output, lanes, local, os.Stderr)
}
