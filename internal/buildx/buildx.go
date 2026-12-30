// Package buildx adds required OCI metadata to the official Woodpecker Buildx plugin.
package buildx

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"

	upstream "codeberg.org/woodpecker-plugins/plugin-docker-buildx/plugin"
	"github.com/RevoTale/ci/internal/candidate"
	"github.com/joho/godotenv"
	"github.com/urfave/cli/v3"
)

var errEmptyMetadata = errors.New("metadata must not be empty")
var errEnvironment = errors.New("cannot load plugin environment file")

type metadataField struct {
	name  string
	help  string
	value string
}

type wrapper struct {
	upstream *upstream.Plugin
	metadata []metadataField
}

// Run validates OCI metadata and runs the official Buildx implementation.
func Run() {
	// Decide before loading plugin env files. A version file cannot opt in to reuse.
	digest, err := reuseDigest()
	if err != nil {
		log.Fatal(err)
	}

	if err := loadPluginEnvironment(); err != nil {
		log.Fatal(err)
	}

	adapter := newWrapper()
	adapter.guard(digest)
	adapter.upstream.Run()
}

func reuseDigest() (string, error) {
	image := os.Getenv("PLUGIN_UCI_IMAGE")
	if image == "" || os.Getenv("CI_PIPELINE_EVENT") != "push" {
		return "", nil
	}

	digest, err := candidate.Read(image)
	if err != nil {
		return "", fmt.Errorf("check candidate build decision: %w", err)
	}

	return digest, nil
}

// Keep upstream argument parsing and mandatory labels even on a cache hit.
// Replace only the action which would start the daemon and call Buildx.
func (adapter *wrapper) guard(digest string) {
	if digest == "" {
		return
	}

	adapter.upstream.App.Action = func(_ context.Context, _ *cli.Command) error {
		log.Printf("Reusing verified candidate %s", digest)

		return nil
	}
}

func newWrapper() *wrapper {
	adapter := &wrapper{metadata: []metadataField{
		{name: "title", help: "Name of the image"},
		{name: "description", help: "What the image runs or provides"},
		{name: "authors", help: "Author names for this image"},
		{name: "licenses", help: "License for this image, for example MIT"},
	}}
	adapter.upstream = upstream.New(nil, "6.1.2")
	adapter.upstream.App.Flags = append(adapter.upstream.App.Flags, adapter.metadataFlags()...)
	adapter.upstream.App.Before = adapter.applyMetadata

	return adapter
}

func (adapter *wrapper) metadataFlags() []cli.Flag {
	flags := make([]cli.Flag, 0, len(adapter.metadata))
	for i := range adapter.metadata {
		field := &adapter.metadata[i]
		flags = append(flags, &cli.StringFlag{
			Name:        field.name,
			Usage:       field.help + " (Woodpecker: settings." + field.name + ")",
			Required:    true,
			Sources:     cli.EnvVars("PLUGIN_" + strings.ToUpper(field.name)),
			Destination: &field.value,
		})
	}

	return flags
}

func (adapter *wrapper) applyMetadata(ctx context.Context, _ *cli.Command) (context.Context, error) {
	for _, field := range adapter.metadata {
		if strings.TrimSpace(field.value) == "" {
			return ctx, fmt.Errorf("%w: %s", errEmptyMetadata, field.name)
		}

		adapter.upstream.Settings.Build.Labels = append(adapter.upstream.Settings.Build.Labels,
			"org.opencontainers.image."+field.name+"="+field.value)
	}

	return ctx, nil
}

// Preserve the official command's environment-file support before parsing flags.
func loadPluginEnvironment() error {
	files := []string{}
	if _, err := os.Stat("/run/drone/env"); err == nil {
		files = append(files, "/run/drone/env")
	}

	if file := os.Getenv("PLUGIN_ENV_FILE"); file != "" {
		files = append(files, file)
	}

	for _, file := range files {
		if err := godotenv.Overload(file); err != nil {
			return fmt.Errorf("%w: %s", errEnvironment, file)
		}
	}

	return nil
}
