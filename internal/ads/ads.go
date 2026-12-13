// Package ads plays ads to free accounts and makes sure they are heard.
//
// Ads are audio files the admin puts in the ads folder (ads_dir). Every
// SongsPerAd new songs, a free listener's next song is refused until an ad
// has played to the end. The server enforces it (see Gate); the page only
// cooperates, so removing the ad code from the page gains nothing.
package ads

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"musicstream/internal/catalog"
)

// Ad is one ad file.
type Ad struct {
	ID       int64 // 1-based, in file-name order
	Title    string
	Path     string
	Duration time.Duration
}

// ProbeFunc returns how long an audio file is (ffprobe in production).
type ProbeFunc func(ctx context.Context, path string) (time.Duration, error)

// Load lists the audio files in dir with their lengths. A missing folder
// means no ads (not an error). A file that can't be read is left out and
// reported in the returned error, next to the ads that did load.
func Load(ctx context.Context, dir string, probe ProbeFunc) ([]Ad, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read ads folder: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && catalog.IsMediaFile(e.Name()) && !catalog.IsVideoFile(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var list []Ad
	var skipped []error
	for _, name := range names {
		path := filepath.Join(dir, name)
		length, err := probe(ctx, path)
		if err != nil || length <= 0 {
			skipped = append(skipped, fmt.Errorf("skipped ad %q: %v", name, err))
			continue
		}
		list = append(list, Ad{
			ID:       int64(len(list) + 1),
			Title:    strings.TrimSuffix(name, filepath.Ext(name)),
			Path:     path,
			Duration: length,
		})
	}
	return list, errors.Join(skipped...)
}

// Pick chooses a random ad, avoiding the one with ID last when there is a
// choice, so the same ad doesn't play twice in a row. list must not be empty.
func Pick(list []Ad, last int64) Ad {
	if len(list) == 1 {
		return list[0]
	}
	for {
		ad := list[rand.IntN(len(list))]
		if ad.ID != last {
			return ad
		}
	}
}
