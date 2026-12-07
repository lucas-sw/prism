package main

import (
	"context"
	"os/signal"
	"syscall"

	"example.com/single-service/apps/echo/internal/bootstrap"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	bootstrap.Run(ctx)
}
