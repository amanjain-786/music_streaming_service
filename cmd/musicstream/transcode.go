package main

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"musicstream/internal/catalog"
	"musicstream/internal/config"
	"musicstream/internal/hls"
	"musicstream/internal/store"
)

// defaultJobs runs one ffmpeg per two CPU cores, at most four. ffmpeg's AAC
// encoder is mostly single-threaded per stream, so a few songs at once use
// the machine well without making it unusable.
func defaultJobs() int {
	return min(4, max(1, runtime.NumCPU()/2))
}

type transcodeJob struct {
	songID      int64
	title, hash string
	source      string
}

// songsToTranscode lists available audio songs that have no encrypted
// stream yet (all of them with redo). Videos are left out: they stream as
// plain files behind expiring links.
func songsToTranscode(ctx context.Context, st *store.Store, redo bool) ([]transcodeJob, error) {
	media, err := st.AvailableSongs(ctx)
	if err != nil {
		return nil, err
	}
	streamed, err := st.StreamedSongs(ctx)
	if err != nil {
		return nil, err
	}
	var todo []transcodeJob
	for _, m := range media {
		if catalog.IsVideoFile(m.FilePath) {
			continue
		}
		if _, done := streamed[m.ID]; done && !redo {
			continue
		}
		todo = append(todo, transcodeJob{songID: m.ID, title: m.Title, hash: m.ContentHash, source: m.FilePath})
	}
	return todo, nil
}

func transcode(ctx context.Context, st *store.Store, cfg config.Config, jobs int, redo bool) error {
	if jobs < 1 {
		return errors.New("--jobs must be at least 1")
	}
	for _, program := range []string{cfg.FFmpegPath, cfg.FFprobePath} {
		if _, err := exec.LookPath(program); err != nil {
			return fmt.Errorf("can't run %q: install ffmpeg or set ffmpeg_path and ffprobe_path in the config: %w", program, err)
		}
	}
	t := &hls.Transcoder{FFmpeg: cfg.FFmpegPath, FFprobe: cfg.FFprobePath, Dir: cfg.HLSDir}

	// Tidy hls_dir first: remove half-finished work from an interrupted run,
	// and folders whose key isn't in the database (undecryptable).
	streamed, err := st.StreamedSongs(ctx)
	if err != nil {
		return err
	}
	keep := map[string]bool{}
	for _, hash := range streamed {
		keep[hash] = true
	}
	removed, err := t.Clean(keep)
	if err != nil {
		return fmt.Errorf("clean %s: %w", cfg.HLSDir, err)
	}
	if removed > 0 {
		fmt.Fprintf(stdout, "Removed %d leftover folder(s) from %s.\n", removed, cfg.HLSDir)
	}

	// Every audio song, then keep the ones that need work: new songs, songs
	// whose folder has gone missing, or all of them with --redo.
	all, err := songsToTranscode(ctx, st, true)
	if err != nil {
		return err
	}
	var todo []transcodeJob
	for _, job := range all {
		if _, done := streamed[job.songID]; redo || !done || !t.Exists(job.hash) {
			todo = append(todo, job)
		}
	}
	if len(todo) == 0 {
		fmt.Fprintf(stdout, "All %d song(s) are already transcoded.\n", len(all))
		return nil
	}
	fmt.Fprintf(stdout, "Transcoding %d song(s) into %s with %d job(s). Ctrl+C stops safely.\n", len(todo), cfg.HLSDir, jobs)

	var (
		mu               sync.Mutex
		finished, failed int
		written          int64
		wg               sync.WaitGroup
		queue            = make(chan transcodeJob)
		started          = time.Now()
	)
	for range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range queue {
				begin := time.Now()
				result, err := t.Transcode(ctx, job.hash, job.source)
				if err == nil {
					err = st.SaveSongStream(ctx, store.SongStream{
						SongID: job.songID, Key: result.Key, Levels: result.Levels,
						SourceKbps: result.SourceKbps, Duration: result.Duration, SizeBytes: result.SizeBytes,
					})
				}
				if ctx.Err() != nil {
					return // Ctrl+C: this song is simply left for next time
				}

				mu.Lock()
				finished++
				if err != nil {
					failed++
					fmt.Fprintf(stdout, "[%d/%d] FAILED %s: %v\n", finished, len(todo), job.title, err)
				} else {
					written += result.SizeBytes
					fmt.Fprintf(stdout, "[%d/%d] %s: %s from %dk, %.1f MB, %.1fs\n",
						finished, len(todo), job.title, levelNames(result.Levels), result.SourceKbps,
						float64(result.SizeBytes)/1e6, time.Since(begin).Seconds())
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, job := range todo {
		select {
		case queue <- job:
		case <-ctx.Done():
			break feed
		}
	}
	close(queue)
	wg.Wait()

	fmt.Fprintf(stdout, "Transcoded %d song(s), %.1f MB, in %s.\n",
		finished-failed, float64(written)/1e6, time.Since(started).Round(time.Second))
	if ctx.Err() != nil {
		return errors.New("stopped; run transcode again to continue where it left off")
	}
	if failed > 0 {
		return fmt.Errorf("%d song(s) failed; they still play as plain files", failed)
	}
	return nil
}

// levelNames turns [64 128] into "64k+128k".
func levelNames(levels []int) string {
	names := make([]string, len(levels))
	for i, kbps := range levels {
		names[i] = strconv.Itoa(kbps) + "k"
	}
	return strings.Join(names, "+")
}
