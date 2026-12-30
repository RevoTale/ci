// Command ci-release runs this repository's protected GitHub Actions steps.
// It is never shipped to Woodpecker consumers.
package main

import (
	"context"
	"log"
	"os"

	"github.com/RevoTale/ci/internal/release"
)

func main() {
	if err := release.RunRepository(context.Background(), os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}
