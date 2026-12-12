package hls

import (
	"bufio"
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// An HLS stream is described by two kinds of playlist (plain-text .m3u8):
//
// The master playlist lists the quality levels:
//
//	#EXTM3U
//	#EXT-X-STREAM-INF:BANDWIDTH=70400,CODECS="mp4a.40.2"
//	64.m3u8
//	#EXT-X-STREAM-INF:BANDWIDTH=140800,CODECS="mp4a.40.2"
//	128.m3u8
//
// A media playlist lists one level's chunks in order, and the key:
//
//	#EXTM3U
//	#EXT-X-TARGETDURATION:6
//	#EXT-X-MEDIA-SEQUENCE:0
//	#EXT-X-KEY:METHOD=AES-128,URI="key?t=..."
//	#EXTINF:6.013,
//	/hls/42/128/seg_00000.ts?t=...
//	...
//	#EXT-X-ENDLIST

// SegmentName is the only file name a chunk can have. Checking against it
// keeps anything else (like "../../plays.db") out of chunk URLs.
var SegmentName = regexp.MustCompile(`^seg_[0-9]{5}\.ts$`)

const keyPlaceholder = `#EXT-X-KEY:METHOD=AES-128,URI="key"`

// MasterPlaylist lists the levels. BANDWIDTH must be the peak bits per
// second including container overhead (MPEG-TS adds roughly 10% for audio);
// players use it to pick a level their connection can sustain.
func MasterPlaylist(levels []int, uri func(kbps int) string) []byte {
	var b strings.Builder
	b.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
	for _, kbps := range levels {
		fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,CODECS=\"mp4a.40.2\"\n%s\n", kbps*1100, uri(kbps))
	}
	return []byte(b.String())
}

// RewriteMediaPlaylist turns a stored media playlist into the one a client
// receives: the key line points at keyURI, and every chunk name becomes the
// URL chunkURI returns for it. Tokens are added at this point, per request,
// which is why playlists are never served as static files.
func RewriteMediaPlaylist(stored []byte, keyURI string, chunkURI func(name string) string) ([]byte, error) {
	var out bytes.Buffer
	sawKey := false
	scanner := bufio.NewScanner(bytes.NewReader(stored))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			sawKey = true
			fmt.Fprintf(&out, "#EXT-X-KEY:METHOD=AES-128,URI=%q\n", keyURI)
		case strings.HasPrefix(line, "#"):
			out.WriteString(line + "\n")
		case SegmentName.MatchString(line):
			out.WriteString(chunkURI(line) + "\n")
		default:
			return nil, fmt.Errorf("unexpected line in stored playlist: %q", line)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !sawKey {
		// Never hand out a playlist that would make the player expect plain chunks.
		return nil, fmt.Errorf("stored playlist has no #EXT-X-KEY line")
	}
	return out.Bytes(), nil
}

// chunk is one entry of a media playlist written by ffmpeg.
type chunk struct {
	name string
	seq  uint64 // media sequence number: decides the IV
}

// encryptPlaylist reads the playlist ffmpeg wrote, returns its chunks with
// their sequence numbers, and returns the playlist to store: the same, plus
// the key line (with a placeholder URI) before the first chunk.
func encryptPlaylist(plain []byte) ([]chunk, []byte, error) {
	var chunks []chunk
	var out bytes.Buffer
	var first uint64
	insertedKey := false
	scanner := bufio.NewScanner(bytes.NewReader(plain))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			return nil, nil, fmt.Errorf("ffmpeg output is already encrypted")
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			n, err := strconv.ParseUint(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"), 10, 64)
			if err != nil {
				return nil, nil, fmt.Errorf("bad media sequence %q", line)
			}
			first = n
		case strings.HasPrefix(line, "#EXTINF:") && !insertedKey:
			out.WriteString(keyPlaceholder + "\n")
			insertedKey = true
		case !strings.HasPrefix(line, "#"):
			if !SegmentName.MatchString(line) {
				return nil, nil, fmt.Errorf("unexpected chunk name %q", line)
			}
			chunks = append(chunks, chunk{name: line, seq: first + uint64(len(chunks))})
		}
		out.WriteString(line + "\n")
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, err
	}
	if len(chunks) == 0 {
		return nil, nil, fmt.Errorf("ffmpeg wrote no chunks")
	}
	return chunks, out.Bytes(), nil
}
