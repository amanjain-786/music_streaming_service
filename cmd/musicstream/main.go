// Command musicstream is a self-hosted music and video streaming server.
//
//	musicstream [server]          run the web server (default)
//	musicstream scan              update the media catalog from disk
//	musicstream reset-play-data   clear play counts and resume positions
//
// Every command accepts --config path/to/config.json.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"

	"musicstream/internal/catalog"
	"musicstream/internal/config"
	"musicstream/internal/server"
	"musicstream/internal/store"
)

func main() {
	// ctx is cancelled on Ctrl+C, which lets the server shut down cleanly.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	command := "server"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}

	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	configPath := flags.String("config", "config.json", "path to the shared JSON config")
	confirmReset := flags.Bool("yes", false, "confirm destructive play-data reset")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
	}

	switch command {
	case "server", "scan":
	case "reset-play-data":
		if !*confirmReset {
			return errors.New("reset-play-data deletes play counts and resume positions; rerun with --yes to confirm")
		}
	default:
		return fmt.Errorf("unknown command %q; use server, scan, or reset-play-data", command)
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	st, err := store.Open(ctx, cfg.DatabasePath)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer st.Close()

	switch command {
	case "scan":
		return scan(ctx, st, cfg.MediaRoots)
	case "reset-play-data":
		if err := st.ResetPlayData(ctx); err != nil {
			return err
		}
		fmt.Println("Play counts and resume positions were cleared; the catalog was preserved.")
		return nil
	default:
		logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
		srv, err := server.New(st, server.Config{
			MediaRoots:      cfg.MediaRoots,
			CredentialsFile: cfg.Credentials,
		}, logger)
		if err != nil {
			return err
		}
		return srv.ListenAndServe(ctx, cfg.ListenAddress)
	}
}

func scan(ctx context.Context, st *store.Store, roots []string) error {
	result, err := catalog.Scan(ctx, st.DB(), roots)
	if err != nil {
		return err
	}
	for _, d := range result.Duplicates {
		fmt.Printf("Duplicate content %s: %q matches %q\n", d.ContentHash, d.Path, d.OriginalPath)
	}
	fmt.Printf("Catalog scan complete: %d root(s), %d file(s), %d hashed, %d unchanged, %d unavailable location(s).\n",
		result.RootsScanned, result.FilesFound, result.FilesHashed,
		result.FilesUnchanged, result.LocationsMissing)
	return nil
}
