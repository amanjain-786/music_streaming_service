// Package hls turns songs into encrypted HTTP Live Streaming (HLS) chunks
// and builds the playlists that tell a player where those chunks are.
//
// The pipeline, for one song:
//
//	original.m4a ──ffprobe──► bitrate, duration
//	             ──ffmpeg───► decode once, encode AAC at each level,
//	                           cut into 6-second MPEG-TS chunks (plain)
//	             ──Go───────► encrypt every chunk with AES-128-CBC
//	                           (one random key per song, IV = chunk number)
//	hls/<content_hash>/64/index.m3u8, seg_00000.ts, seg_00001.ts, ...
//	                  /128/...
//
// The key goes in the database, never on disk next to the chunks.
// See learnings/04-transcoding-and-hls.md for the full story.
package hls

// Ladder is every bitrate (kbps) a song can be encoded at, lowest first.
// 64k is the "slow network" level, 128k is the everyday level, and 256k is
// for high-quality originals.
var Ladder = []int{64, 128, 256}

// ChooseLevels picks the bitrates worth making for an original encoded at
// sourceKbps. The lowest level is always made. A higher level is only made
// if the original has at least that much quality (with 5% slack, because a
// "256k" file often measures 250k): re-encoding a 128k MP3 at 256k doubles
// the size and can't put back detail the original never had.
func ChooseLevels(sourceKbps int) []int {
	levels := []int{Ladder[0]}
	if sourceKbps <= 0 {
		// Bitrate unknown: make the everyday level too, but don't guess higher.
		return append(levels, Ladder[1])
	}
	for _, kbps := range Ladder[1:] {
		if kbps*100 <= sourceKbps*105 {
			levels = append(levels, kbps)
		}
	}
	return levels
}
