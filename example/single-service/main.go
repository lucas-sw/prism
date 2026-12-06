package main

import (
	"context"
	"os/signal"
	"syscall"

	"example.com/single-service/internal/gen/app"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	app.MustRun(ctx)
}
