// SPDX-License-Identifier: AGPL-3.0-or-later

// Command seekgo runs the Seekgo metasearch server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"

	"github.com/gureetk/seekgo/internal/cacerts"
	"github.com/gureetk/seekgo/internal/config"
	"github.com/gureetk/seekgo/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr, os.Getenv)
	stop()
	os.Exit(code)
}

// run is main without the process globals, so tests can drive it.
func run(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("seekgo", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "config file `path` (default: $"+config.EnvConfig+", then "+config.DefaultPath+")")
	listen := fs.String("listen", "", "listen `address`, overriding the config and environment, e.g. 0.0.0.0:8087")
	checkConfig := fs.Bool("check-config", false, "print the effective config and exit")
	healthcheck := fs.Bool("healthcheck", false, "query /healthz on the configured listen address; exit 0 if healthy")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: seekgo [flags]\n\nFlags:\n")
		fs.PrintDefaults()
		fmt.Fprintf(stderr, "\nEnvironment overrides:\n")
		for _, o := range config.EnvOverrides {
			fmt.Fprintf(stderr, "  %-26s %s\n", o.Name, o.Key)
		}
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "seekgo: unexpected argument %q\n", fs.Arg(0))
		fs.Usage()
		return 2
	}

	if *showVersion {
		fmt.Fprintln(stdout, "seekgo", fullVersion(), runtime.Version(), runtime.GOOS+"/"+runtime.GOARCH)
		return 0
	}

	cfg, path, err := config.Load(*configPath, getenv)
	if err != nil {
		fmt.Fprintln(stderr, "seekgo:", err)
		return 1
	}
	if *listen != "" {
		cfg.Server.Listen = *listen
		if err := cfg.Validate(); err != nil {
			fmt.Fprintln(stderr, "seekgo: -listen:", err)
			return 1
		}
	}

	switch {
	case *checkConfig:
		return printConfig(stdout, stderr, cfg, path)
	case *healthcheck:
		if err := checkHealth(ctx, cfg.Server.Listen); err != nil {
			fmt.Fprintln(stderr, "seekgo: unhealthy:", err)
			return 1
		}
		return 0
	}

	log := newLogger(stderr, cfg.Server.LogLevel)
	if err := serve(ctx, log, cfg, path); err != nil {
		log.Error("exiting", "err", err)
		return 1
	}
	return 0
}

func serve(ctx context.Context, log *slog.Logger, cfg *config.Config, path string) error {
	fallback, err := cacerts.Install()
	if err != nil {
		return err
	}
	if fallback {
		log.Warn("this host has no CA roots; using the embedded fallback bundle")
	}

	srv, err := server.New(cfg, log, fullVersion())
	if err != nil {
		return err
	}
	if cfg.Server.Secret == "" {
		log.Info("server.secret is empty; image URLs are signed with a random key until the next start")
	}
	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return err
	}
	file := path
	if file == "" {
		file = "none (built-in defaults)"
	}
	log.Info("seekgo started", "version", fullVersion(), "go", runtime.Version(),
		"config", file, "listen", cfg.Server.Listen)
	if err := srv.Serve(ctx, ln); err != nil {
		return err
	}
	log.Info("stopped")
	return nil
}

func printConfig(stdout, stderr io.Writer, cfg *config.Config, path string) int {
	out, err := cfg.Effective()
	if err != nil {
		fmt.Fprintln(stderr, "seekgo:", err)
		return 1
	}
	if path == "" {
		path = "none (built-in defaults)"
	}
	fmt.Fprintf(stdout, "# seekgo %s effective config\n# config file: %s\n\n%s", fullVersion(), path, out)
	return 0
}

func newLogger(w io.Writer, level string) *slog.Logger {
	var l slog.Level
	_ = l.UnmarshalText([]byte(level)) // validated by config
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: l}))
}

// fullVersion adds the VCS revision Go stamps into the binary, when there
// is one and the version does not already carry it.
func fullVersion() string {
	if version != "dev" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version
	}
	var rev, dirty string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "-dirty"
			}
		}
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if rev == "" {
		return version
	}
	return version + "-" + rev + dirty
}
