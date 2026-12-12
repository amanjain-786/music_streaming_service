package hls

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ChunkSeconds is the target length of one chunk. Apple recommends 6s:
// shorter chunks mean more requests, longer ones make starting and seeking
// slower and make level switches less responsive.
const ChunkSeconds = 6

// contentHash is what a song's folder is named after (SHA-256 hex from the
// catalog). Checking it means a folder name can never be a path.
var contentHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Transcoder runs ffprobe and ffmpeg and writes encrypted chunks under Dir.
type Transcoder struct {
	FFmpeg  string // program name or path
	FFprobe string
	Dir     string // hls_dir: one folder per song, named by content hash
}

// Result is what the database needs to know about a transcoded song.
type Result struct {
	Key        []byte
	Levels     []int
	SourceKbps int
	Duration   float64
	SizeBytes  int64
}

// Probe is what ffprobe tells us about an original file.
type Probe struct {
	Kbps     int     // audio bitrate; 0 if the file doesn't say
	Duration float64 // seconds
}

// ErrNoAudio means the file has no audio stream to transcode.
var ErrNoAudio = errors.New("no audio stream")

// Probe asks ffprobe for the bitrate and length of a file's first audio stream.
func (t *Transcoder) Probe(ctx context.Context, source string) (Probe, error) {
	cmd := exec.CommandContext(ctx, t.FFprobe,
		"-v", "error",
		"-select_streams", "a:0", // the first audio stream only
		"-show_entries", "stream=bit_rate:format=bit_rate,duration",
		"-of", "json",
		source)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return Probe{}, fmt.Errorf("ffprobe: %w: %s", err, lastLine(stderr.String()))
	}
	var info struct {
		Streams []struct {
			BitRate string `json:"bit_rate"`
		} `json:"streams"`
		Format struct {
			BitRate  string `json:"bit_rate"`
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return Probe{}, fmt.Errorf("read ffprobe output: %w", err)
	}
	if len(info.Streams) == 0 {
		return Probe{}, ErrNoAudio
	}
	// The stream's own bitrate is the best answer. Some files only record the
	// whole file's bitrate, which also counts cover art, so it's the fallback.
	bps, _ := strconv.Atoi(info.Streams[0].BitRate)
	if bps == 0 {
		bps, _ = strconv.Atoi(info.Format.BitRate)
	}
	duration, _ := strconv.ParseFloat(info.Format.Duration, 64)
	return Probe{Kbps: bps / 1000, Duration: duration}, nil
}

// Transcode makes the encrypted HLS version of one song in Dir/<hash>/,
// replacing any earlier one. Nothing is visible in Dir/<hash> until every
// level is complete: the work happens in a temporary folder that is renamed
// into place at the end, so a crash or Ctrl+C never leaves half a song.
func (t *Transcoder) Transcode(ctx context.Context, hash, source string) (Result, error) {
	if !contentHash.MatchString(hash) {
		return Result{}, fmt.Errorf("invalid content hash %q", hash)
	}
	probe, err := t.Probe(ctx, source)
	if err != nil {
		return Result{}, err
	}
	levels := ChooseLevels(probe.Kbps)

	if err := os.MkdirAll(t.Dir, 0o755); err != nil {
		return Result{}, err
	}
	work, err := os.MkdirTemp(t.Dir, ".tmp-"+hash[:12]+"-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(work) // the plain chunks never outlive this function

	plainDir := filepath.Join(work, "plain")
	if err := t.runFFmpeg(ctx, source, plainDir, levels); err != nil {
		return Result{}, err
	}

	// One random key per song. crypto/rand, never math/rand: the key is the
	// entire secret, so it must be unpredictable.
	key := make([]byte, KeySize)
	if _, err := rand.Read(key); err != nil {
		return Result{}, err
	}
	encDir := filepath.Join(work, "enc")
	var size int64
	for _, kbps := range levels {
		n, err := encryptLevel(key, filepath.Join(plainDir, strconv.Itoa(kbps)), filepath.Join(encDir, strconv.Itoa(kbps)))
		if err != nil {
			return Result{}, fmt.Errorf("encrypt %dk: %w", kbps, err)
		}
		size += n
	}

	final := filepath.Join(t.Dir, hash)
	if err := os.RemoveAll(final); err != nil {
		return Result{}, err
	}
	if err := os.Rename(encDir, final); err != nil {
		return Result{}, err
	}
	return Result{Key: key, Levels: levels, SourceKbps: probe.Kbps, Duration: probe.Duration, SizeBytes: size}, nil
}

// runFFmpeg decodes the original once and encodes every level in the same
// run, each cut into chunks with its own playlist: plainDir/<kbps>/index.m3u8.
func (t *Transcoder) runFFmpeg(ctx context.Context, source, plainDir string, levels []int) error {
	args := []string{
		"-nostdin", "-hide_banner", "-loglevel", "error",
		"-i", source,
		"-vn", "-sn", "-dn", // audio only: drop cover art, subtitles, data
		"-map_metadata", "-1", // drop tags: chunks shouldn't carry the file's metadata
	}
	streamMap := make([]string, len(levels))
	for i, kbps := range levels {
		// Each -map makes one more output audio stream from the same input
		// audio; -b:a:<i> sets the bitrate of output stream i.
		args = append(args, "-map", "0:a:0")
		streamMap[i] = fmt.Sprintf("a:%d,name:%d", i, kbps)
	}
	args = append(args,
		"-c:a", "aac", // AAC-LC: plays everywhere HLS does
		"-ac", "2", // stereo
		"-ar", "44100", // CD sample rate for every level
	)
	for i, kbps := range levels {
		args = append(args, fmt.Sprintf("-b:a:%d", i), fmt.Sprintf("%dk", kbps))
	}
	args = append(args,
		"-f", "hls",
		"-hls_time", strconv.Itoa(ChunkSeconds),
		"-hls_playlist_type", "vod", // a finished file: all chunks listed, ends with #EXT-X-ENDLIST
		"-hls_segment_type", "mpegts",
		"-hls_segment_filename", filepath.Join(plainDir, "%v", "seg_%05d.ts"),
		"-var_stream_map", strings.Join(streamMap, " "), // %v becomes each stream's name
		filepath.Join(plainDir, "%v", "index.m3u8"),
	)

	cmd := exec.CommandContext(ctx, t.FFmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("ffmpeg: %w: %s", err, lastLine(stderr.String()))
	}
	return nil
}

// encryptLevel encrypts every chunk ffmpeg wrote for one level into outDir
// and writes the playlist with its key line. It returns the bytes written.
func encryptLevel(key []byte, plainDir, outDir string) (int64, error) {
	playlist, err := os.ReadFile(filepath.Join(plainDir, "index.m3u8"))
	if err != nil {
		return 0, err
	}
	chunks, stored, err := encryptPlaylist(playlist)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, err
	}
	var size int64
	for _, c := range chunks {
		plain, err := os.ReadFile(filepath.Join(plainDir, c.name))
		if err != nil {
			return 0, err
		}
		encrypted, err := EncryptChunk(key, c.seq, plain)
		if err != nil {
			return 0, err
		}
		if err := os.WriteFile(filepath.Join(outDir, c.name), encrypted, 0o644); err != nil {
			return 0, err
		}
		size += int64(len(encrypted))
	}
	if err := os.WriteFile(filepath.Join(outDir, "index.m3u8"), stored, 0o644); err != nil {
		return 0, err
	}
	return size + int64(len(stored)), nil
}

// Clean deletes what doesn't belong in Dir: leftover temporary folders from
// an interrupted run, and song folders the database has no key for (they
// can never be decrypted). Only folders named like a content hash or a
// temporary folder are touched; anything else in Dir is left alone.
func (t *Transcoder) Clean(keep map[string]bool) (removed int, err error) {
	entries, err := os.ReadDir(t.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	for _, e := range entries {
		name := e.Name()
		stale := strings.HasPrefix(name, ".tmp-") || (contentHash.MatchString(name) && !keep[name])
		if !e.IsDir() || !stale {
			continue
		}
		if err := os.RemoveAll(filepath.Join(t.Dir, name)); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

// Exists reports whether a song's folder is present.
func (t *Transcoder) Exists(hash string) bool {
	if !contentHash.MatchString(hash) {
		return false
	}
	info, err := os.Stat(filepath.Join(t.Dir, hash))
	return err == nil && info.IsDir()
}

// PlaylistPath is where a level's stored playlist lives.
func PlaylistPath(dir, hash string, kbps int) (string, error) {
	if !contentHash.MatchString(hash) {
		return "", fmt.Errorf("invalid content hash %q", hash)
	}
	return filepath.Join(dir, hash, strconv.Itoa(kbps), "index.m3u8"), nil
}

// ChunkPath is where a chunk lives. The name must match SegmentName.
func ChunkPath(dir, hash string, kbps int, name string) (string, error) {
	if !contentHash.MatchString(hash) || !SegmentName.MatchString(name) {
		return "", fmt.Errorf("invalid chunk %q/%q", hash, name)
	}
	return filepath.Join(dir, hash, strconv.Itoa(kbps), name), nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
