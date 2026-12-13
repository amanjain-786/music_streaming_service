// Command musicstream is a self-hosted music and video streaming server.
//
//	musicstream [server]                       run the web server (default)
//	musicstream scan                           update the media catalog from disk
//	musicstream transcode [--jobs N] [--redo]  make encrypted HLS chunks of new songs (needs ffmpeg)
//	musicstream reset-play-data --yes          clear play counts and resume positions
//	musicstream add-user [--admin] [--plan free|pro|ultra] <name>
//	                                           create an account (asks for a password; plan defaults to free)
//	musicstream reset-password <name>          set a new password (asks for it)
//	musicstream import-users [--admin <name>]  one-time copy of users.txt into the database
//
// Every command accepts --config path/to/config.json. Flags go before the
// user name: `add-user --admin aman`, not `add-user aman --admin`.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"time"

	"golang.org/x/term"

	"musicstream/internal/ads"
	"musicstream/internal/auth"
	"musicstream/internal/catalog"
	"musicstream/internal/config"
	"musicstream/internal/hls"
	"musicstream/internal/server"
	"musicstream/internal/store"
)

// stdin and stdout are variables so tests can feed in passwords.
var (
	stdin  io.Reader = os.Stdin
	stdout io.Writer = os.Stdout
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
	makeAdmin := flags.Bool("admin", false, "add-user: make the account an admin")
	plan := flags.String("plan", "free", "add-user: the account's plan: free, pro or ultra")
	importAdmin := flags.String("admin-user", "", "import-users: which imported user becomes admin")
	importFile := flags.String("file", "", "import-users: credentials file (default: credentials_file from the config)")
	jobs := flags.Int("jobs", defaultJobs(), "transcode: songs to transcode at the same time")
	redo := flags.Bool("redo", false, "transcode: transcode every song again, not just new ones")
	if err := flags.Parse(args); err != nil {
		return err
	}

	wantArgs := 0
	switch command {
	case "server", "scan", "import-users", "transcode":
	case "reset-play-data":
		if !*confirmReset {
			return errors.New("reset-play-data deletes play counts and resume positions; rerun with --yes to confirm")
		}
	case "add-user", "reset-password":
		wantArgs = 1
	default:
		return fmt.Errorf("unknown command %q; use server, scan, transcode, reset-play-data, add-user, reset-password or import-users", command)
	}
	if flags.NArg() != wantArgs {
		if wantArgs == 1 {
			return fmt.Errorf("usage: musicstream %s [flags] <username>", command)
		}
		return fmt.Errorf("unexpected arguments: %s", strings.Join(flags.Args(), " "))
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
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))

	switch command {
	case "scan":
		return scan(ctx, st, cfg)
	case "transcode":
		return transcode(ctx, st, cfg, *jobs, *redo)
	case "reset-play-data":
		if err := st.ResetPlayData(ctx); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Play counts and resume positions were cleared; the catalog was preserved.")
		return nil
	}

	authService, err := auth.NewService(ctx, st, logger)
	if err != nil {
		return err
	}
	switch command {
	case "add-user":
		return addUser(ctx, authService, flags.Arg(0), *makeAdmin, *plan)
	case "reset-password":
		return resetPassword(ctx, st, authService, flags.Arg(0))
	case "import-users":
		file := *importFile
		if file == "" {
			file = cfg.Credentials
		}
		return importUsers(ctx, st, file, *importAdmin)
	default:
		adList := loadAds(ctx, cfg, logger)
		srv, err := server.New(st, authService, server.Config{HLSDir: cfg.HLSDir, FFmpeg: cfg.FFmpegPath, Ads: adList}, logger)
		if err != nil {
			return err
		}
		return srv.ListenAndServe(ctx, cfg.ListenAddress)
	}
}

// loadAds reads the ads folder for free accounts. Problems only turn ads
// off (or skip one file): they never stop the server.
func loadAds(ctx context.Context, cfg config.Config, logger *slog.Logger) []ads.Ad {
	probe := &hls.Transcoder{FFprobe: cfg.FFprobePath}
	list, err := ads.Load(ctx, cfg.AdsDir, func(ctx context.Context, path string) (time.Duration, error) {
		info, err := probe.Probe(ctx, path)
		return time.Duration(info.Duration * float64(time.Second)), err
	})
	if err != nil {
		logger.Warn("some ads could not be read", "dir", cfg.AdsDir, "err", err)
	}
	if len(list) == 0 {
		logger.Info("no ads found: free accounts listen without ads", "dir", cfg.AdsDir)
	} else {
		logger.Info("ads loaded for free accounts", "count", len(list), "dir", cfg.AdsDir)
	}
	return list
}

func scan(ctx context.Context, st *store.Store, cfg config.Config) error {
	result, err := catalog.Scan(ctx, st.DB(), cfg.MediaRoots)
	if err != nil {
		return err
	}
	for _, d := range result.Duplicates {
		fmt.Fprintf(stdout, "Duplicate content %s: %q matches %q\n", d.ContentHash, d.Path, d.OriginalPath)
	}
	fmt.Fprintf(stdout, "Catalog scan complete: %d root(s), %d file(s), %d hashed, %d unchanged, %d unavailable location(s).\n",
		result.RootsScanned, result.FilesFound, result.FilesHashed,
		result.FilesUnchanged, result.LocationsMissing)

	// The catalog points at the originals, wherever they are; the encrypted
	// copies are made by a separate command, so remind about new songs.
	todo, err := songsToTranscode(ctx, st, false)
	if err != nil {
		return err
	}
	if len(todo) > 0 {
		fmt.Fprintf(stdout, "%d song(s) are not transcoded yet and stream as plain files; run: musicstream transcode\n", len(todo))
	}
	return nil
}

func addUser(ctx context.Context, svc *auth.Service, username string, admin bool, plan string) error {
	if err := auth.ValidateUsername(username); err != nil {
		return err
	}
	if !auth.ValidPlan(plan) {
		return fmt.Errorf("--plan must be free, pro or ultra, not %q", plan)
	}
	password, err := askNewPassword()
	if err != nil {
		return err
	}
	role := "user"
	if admin {
		role = "admin"
	}
	if _, err := svc.CreateUser(ctx, username, password, role, plan); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Created %s %q on the %s plan.\n", role, username, plan)
	return nil
}

// resetPassword is the way back in if the only admin forgets their password.
// Run it while the server is stopped (or restart the server afterwards), so
// the server's in-memory session table picks up the change.
func resetPassword(ctx context.Context, st *store.Store, svc *auth.Service, username string) error {
	u, err := st.UserByUsername(ctx, username)
	if errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("no user named %q", username)
	}
	if err != nil {
		return err
	}
	password, err := askNewPassword()
	if err != nil {
		return err
	}
	if err := svc.ResetPassword(ctx, u.ID, password); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Password changed for %q; they were signed out everywhere.\n", u.Username)
	return nil
}

// importUsers copies the old plain-text users.txt into the database, hashing
// each password. Existing usernames are skipped, so running it twice is safe.
func importUsers(ctx context.Context, st *store.Store, file, adminName string) error {
	creds, err := auth.ReadCredentialsFile(file)
	if err != nil {
		return fmt.Errorf("read %s: %w", file, err)
	}
	imported, adminFound := 0, false
	for _, c := range creds {
		role := "user"
		if strings.EqualFold(c.Username, adminName) {
			role, adminFound = "admin", true
		}
		if err := auth.ValidateUsername(c.Username); err != nil {
			fmt.Fprintf(stdout, "skipped %q: %v\n", c.Username, err)
			continue
		}
		hash, err := auth.HashImportedPassword(c.Password)
		if err != nil {
			fmt.Fprintf(stdout, "skipped %q: %v\n", c.Username, err)
			continue
		}
		// The people in the old users.txt used the app before plans: pro.
		if _, err := st.CreateUser(ctx, c.Username, hash, role, auth.PlanPro); errors.Is(err, store.ErrUsernameTaken) {
			fmt.Fprintf(stdout, "skipped %q: already exists\n", c.Username)
			continue
		} else if err != nil {
			return err
		}
		imported++
		note := ""
		if auth.ValidatePassword(c.Password) != nil {
			note = " (weak password: ask them to change it)"
		}
		fmt.Fprintf(stdout, "imported %s %q%s\n", role, c.Username, note)
	}
	if adminName != "" && !adminFound {
		fmt.Fprintf(stdout, "warning: %q was not in %s, so nobody was made admin\n", adminName, file)
	}
	fmt.Fprintf(stdout, "Imported %d user(s). Passwords are now stored as bcrypt hashes: delete %s.\n", imported, file)
	return nil
}

// askNewPassword reads a password twice. In a terminal the typing is hidden;
// when input is piped (scripts, tests) it reads two lines.
func askNewPassword() (string, error) {
	first, err := readSecret("New password: ")
	if err != nil {
		return "", err
	}
	if err := auth.ValidatePassword(first); err != nil {
		return "", err
	}
	second, err := readSecret("Repeat password: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("the passwords don't match")
	}
	return first, nil
}

var lineReader *bufio.Reader

func readSecret(prompt string) (string, error) {
	fmt.Fprint(stdout, prompt)
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		secret, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stdout)
		return string(secret), err
	}
	if lineReader == nil {
		lineReader = bufio.NewReader(stdin)
	}
	line, err := lineReader.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}
