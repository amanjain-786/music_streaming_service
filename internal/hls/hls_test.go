package hls

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestChooseLevels(t *testing.T) {
	cases := map[int][]int{
		0:   {64, 128}, // unknown bitrate
		48:  {64},
		96:  {64},
		128: {64, 128},
		124: {64, 128}, // a "128k" file that measures a bit under
		192: {64, 128},
		250: {64, 128, 256},
		320: {64, 128, 256},
		900: {64, 128, 256}, // lossless
	}
	for source, want := range cases {
		if got := ChooseLevels(source); !reflect.DeepEqual(got, want) {
			t.Errorf("ChooseLevels(%d) = %v; want %v", source, got, want)
		}
	}
}

func TestEncryptChunkRoundTrip(t *testing.T) {
	key := bytes.Repeat([]byte{7}, KeySize)
	for _, size := range []int{0, 1, 15, 16, 17, 188 * 100} {
		plain := bytes.Repeat([]byte{0x47}, size)
		enc, err := EncryptChunk(key, 3, plain)
		if err != nil {
			t.Fatal(err)
		}
		if len(enc)%16 != 0 || len(enc) <= size-1 {
			t.Fatalf("size %d: encrypted to %d bytes", size, len(enc))
		}
		got, err := DecryptChunk(key, 3, enc)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("size %d: round trip failed: %v", size, err)
		}
	}

	// The IV is the chunk number: the same bytes in chunk 3 and chunk 4
	// encrypt differently, and decrypting with the wrong number corrupts the
	// first block (CBC: the IV only touches the first block).
	plain := bytes.Repeat([]byte("same TS packet.."), 4)
	a, _ := EncryptChunk(key, 3, plain)
	b, _ := EncryptChunk(key, 4, plain)
	if bytes.Equal(a, b) {
		t.Fatal("chunks 3 and 4 encrypted identically; the IV isn't being used")
	}
	wrong, _ := DecryptChunk(key, 4, a)
	if bytes.Equal(wrong[:16], plain[:16]) || !bytes.Equal(wrong[16:], plain[16:]) {
		t.Fatal("wrong IV should garble exactly the first block")
	}
	if got := SequenceIV(258); !bytes.Equal(got, []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1, 2}) {
		t.Fatalf("SequenceIV(258) = %x", got)
	}
}

const ffmpegPlaylist = `#EXTM3U
#EXT-X-VERSION:3
#EXT-X-TARGETDURATION:6
#EXT-X-MEDIA-SEQUENCE:0
#EXT-X-PLAYLIST-TYPE:VOD
#EXTINF:6.013967,
seg_00000.ts
#EXTINF:3.5,
seg_00001.ts
#EXT-X-ENDLIST
`

func TestPlaylists(t *testing.T) {
	chunks, stored, err := encryptPlaylist([]byte(ffmpegPlaylist))
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || chunks[1] != (chunk{"seg_00001.ts", 1}) {
		t.Fatalf("chunks = %+v", chunks)
	}
	if !strings.Contains(string(stored), keyPlaceholder+"\n#EXTINF:6.013967,") {
		t.Fatalf("key line not inserted before the first chunk:\n%s", stored)
	}

	served, err := RewriteMediaPlaylist(stored, "key?t=abc", func(name string) string {
		return "/hls/1/128/" + name + "?t=abc"
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`#EXT-X-KEY:METHOD=AES-128,URI="key?t=abc"`, "/hls/1/128/seg_00001.ts?t=abc", "#EXT-X-ENDLIST"} {
		if !strings.Contains(string(served), want) {
			t.Errorf("served playlist lacks %q:\n%s", want, served)
		}
	}

	// A tampered stored playlist must not become a way to point at other files.
	for _, bad := range []string{
		strings.Replace(ffmpegPlaylist, "seg_00001.ts", "../../plays.db", 1),
		ffmpegPlaylist, // no key line: would make the player expect plain chunks
	} {
		if _, err := RewriteMediaPlaylist([]byte(bad), "k", func(n string) string { return n }); err == nil {
			t.Errorf("accepted bad playlist:\n%s", bad)
		}
	}

	master := string(MasterPlaylist([]int{64, 128}, func(kbps int) string { return strconv.Itoa(kbps) + ".m3u8" }))
	if !strings.Contains(master, "BANDWIDTH=70400,CODECS=\"mp4a.40.2\"\n64.m3u8") || !strings.Contains(master, "BANDWIDTH=140800") {
		t.Fatalf("master:\n%s", master)
	}
}

// TestTranscodeRealFile runs the real ffmpeg on a generated tone, then
// checks every chunk the way a player would: decrypt it with the key and
// the chunk number, and find MPEG-TS packets (sync byte 0x47 every 188 bytes).
func TestTranscodeRealFile(t *testing.T) {
	ffmpeg, err1 := exec.LookPath("ffmpeg")
	ffprobe, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		t.Skip("ffmpeg/ffprobe not installed")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "tone.mp3")
	// 15 seconds of a 440 Hz tone as a 192k MP3.
	gen := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=15",
		"-ac", "2", "-b:a", "192k", source)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("make test tone: %v %s", err, out)
	}

	hlsDir := filepath.Join(dir, "hls")
	tr := &Transcoder{FFmpeg: ffmpeg, FFprobe: ffprobe, Dir: hlsDir}
	hash := strings.Repeat("ab", 32)
	res, err := tr.Transcode(context.Background(), hash, source)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Levels, []int{64, 128}) || res.SourceKbps < 180 || res.Duration < 14.9 || len(res.Key) != KeySize {
		t.Fatalf("result = %+v; want levels [64 128] from ~192k, 15s", res)
	}

	for _, kbps := range res.Levels {
		playlist, err := os.ReadFile(filepath.Join(hlsDir, hash, strconv.Itoa(kbps), "index.m3u8"))
		if err != nil {
			t.Fatal(err)
		}
		chunks, _, err := readStoredChunks(playlist)
		if err != nil || len(chunks) != 3 { // 15s / 6s = 6 + 6 + 3
			t.Fatalf("%dk: %d chunks, %v; want 3", kbps, len(chunks), err)
		}
		for _, c := range chunks {
			encrypted, err := os.ReadFile(filepath.Join(hlsDir, hash, strconv.Itoa(kbps), c.name))
			if err != nil {
				t.Fatal(err)
			}
			plain, err := DecryptChunk(res.Key, c.seq, encrypted)
			if err != nil {
				t.Fatalf("%dk %s: %v", kbps, c.name, err)
			}
			if len(plain)%188 != 0 {
				t.Fatalf("%dk %s: %d bytes is not whole TS packets", kbps, c.name, len(plain))
			}
			for i := 0; i < len(plain); i += 188 {
				if plain[i] != 0x47 {
					t.Fatalf("%dk %s: no TS sync byte at %d after decrypting", kbps, c.name, i)
				}
			}
			if bytes.Equal(plain[:64], encrypted[:64]) {
				t.Fatalf("%dk %s is stored unencrypted", kbps, c.name)
			}
		}
	}

	// Nothing but chunks and playlists on disk: no key file, no plain copies.
	entries, _ := os.ReadDir(hlsDir)
	if len(entries) != 1 || entries[0].Name() != hash {
		t.Fatalf("hls dir holds %v; want only the song's folder", entries)
	}
	filepath.WalkDir(filepath.Join(hlsDir, hash), func(path string, d os.DirEntry, err error) error {
		if !d.IsDir() && !SegmentName.MatchString(d.Name()) && d.Name() != "index.m3u8" {
			t.Errorf("unexpected file %s", path)
		}
		return nil
	})

	// Clean keeps known songs and unrelated folders, and removes orphans and leftovers.
	orphan := strings.Repeat("cd", 32)
	for _, d := range []string{orphan, ".tmp-123", "notes"} {
		os.MkdirAll(filepath.Join(hlsDir, d), 0o755)
	}
	if removed, err := tr.Clean(map[string]bool{hash: true}); err != nil || removed != 2 {
		t.Fatalf("Clean removed %d, %v; want 2", removed, err)
	}
	if !tr.Exists(hash) || tr.Exists(orphan) {
		t.Fatal("Clean removed the wrong folder")
	}
	if _, err := os.Stat(filepath.Join(hlsDir, "notes")); err != nil {
		t.Fatal("Clean removed a folder it doesn't own")
	}
}

// readStoredChunks lists the chunks of a stored (already encrypted) playlist.
func readStoredChunks(playlist []byte) ([]chunk, []byte, error) {
	without := strings.Replace(string(playlist), keyPlaceholder+"\n", "", 1)
	return encryptPlaylist([]byte(without))
}
