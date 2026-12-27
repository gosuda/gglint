package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/gosuda/gglint/cmd/gglint/internal/startup"
	"github.com/gosuda/gglint/internal/cli"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := cli.Main(ctx, startup.Args, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}
