package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"s3-backup-restore/internal/config"
	"s3-backup-restore/internal/s3client"
	"s3-backup-restore/internal/ui"
)

func main() {
	// CLI flags.
	var configPath string
	flag.StringVar(&configPath, "config", "", "Path to TOML config file")
	flag.StringVar(&configPath, "c", "", "Path to TOML config file (shorthand)")
	flag.Parse()

	// Default config path: $HOME/s3-backup-restore.cfg
	if configPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: unable to determine home directory: %v\n", err)
			os.Exit(1)
		}
		configPath = filepath.Join(home, "s3-backup-restore.cfg")
	}

	// Load and validate config.
	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error loading config: %v\n", err)
		os.Exit(1)
	}

	if err := config.Validate(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "Error validating config: %v\n", err)
		os.Exit(1)
	}

	// Initialize S3 client.
	ctx := context.Background()
	client, err := s3client.NewClient(ctx, cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error initializing S3 client: %v\n", err)
		os.Exit(1)
	}

	// Launch TUI.
	app := ui.NewApp(cfg, client)
	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error running application: %v\n", err)
		os.Exit(1)
	}
}
