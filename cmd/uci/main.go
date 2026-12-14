// Command uci runs one Woodpecker release operation.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/RevoTale/ci/internal/release"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := release.Run(ctx, os.Args[1:]); err != nil {
		return fmt.Errorf("uci: %w", err)
	}

	return nil
}
