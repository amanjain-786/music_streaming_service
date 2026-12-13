package server

// Encrypted HLS streaming. How the browser plays song 42:
//
//  1. GET /api/songs/42/hls/master.m3u8     (login cookie)
//     -> the quality levels this song has: 64.m3u8, 128.m3u8, ...
//  2. GET /api/songs/42/hls/128.m3u8        (login cookie)
//     -> the chunk list. Every chunk URL, and the key URL, carry a signed
//        token (?t=) made for this user and this song, valid for an hour.
//  3. GET /api/songs/42/hls/key?t=...       (login cookie AND token)
//     -> the 16-byte AES key. Never cached, rate limited.
//  4. GET /hls/42/128/seg_00000.ts?t=...    (token only)
//     -> an encrypted chunk. hls.js decrypts it with the key and plays it.
//
// What this protects: the network tab shows only encrypted .ts chunks, no
// playable file. A copied chunk URL is useless without the key, and dies
// with its token. The key needs a live, active login of the same user.
// What it doesn't: a logged-in user willing to script the same steps the
// player does. See learnings/04-transcoding-and-hls.md.

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"musicstream/internal/auth"
	"musicstream/internal/hls"
	"musicstream/internal/store"
)

// mediaTokenTTL is how long a chunk, key or file URL keeps working. If it
// runs out (a song paused for over an hour), the next request fails and the
// page fetches a fresh playlist and carries on from the same position.
const mediaTokenTTL = time.Hour

// songStream loads a transcoded song for an HLS request, answering 404 itself.
func (s *Server) songStream(w http.ResponseWriter, r *http.Request) (store.SongStream, bool) {
	songID, ok := pathID(w, r, "id")
	if !ok {
		return store.SongStream{}, false
	}
	stream, err := s.store.SongStream(r.Context(), songID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Song not found", http.StatusNotFound)
		return store.SongStream{}, false
	}
	if err != nil {
		s.serverError(w, "Could not look up song", err)
		return store.SongStream{}, false
	}
	return stream, true
}

func writePlaylist(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	// Playlists hold tokens made for this user right now: never cache them.
	w.Header().Set("Cache-Control", "no-store")
	w.Write(body)
}

// handleHLSMaster lists the song's quality levels. The URIs are relative,
// so "128.m3u8" means /api/songs/{id}/hls/128.m3u8.
func (s *Server) handleHLSMaster(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireActive(w, r); !ok {
		return
	}
	stream, ok := s.songStream(w, r)
	if !ok {
		return
	}
	writePlaylist(w, hls.MasterPlaylist(stream.Levels, func(kbps int) string {
		return strconv.Itoa(kbps) + ".m3u8"
	}))
}

// handleHLSPlaylist sends one level's chunk list with fresh tokens.
func (s *Server) handleHLSPlaylist(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	stream, ok := s.songStream(w, r)
	if !ok {
		return
	}
	name := r.PathValue("playlist")
	kbps, err := strconv.Atoi(strings.TrimSuffix(name, ".m3u8"))
	if !strings.HasSuffix(name, ".m3u8") || err != nil || !stream.HasLevel(kbps) {
		http.Error(w, "No such level", http.StatusNotFound)
		return
	}
	path, err := hls.PlaylistPath(s.hlsDir, stream.ContentHash, kbps)
	if err != nil {
		s.serverError(w, "Could not find playlist", err)
		return
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		// In the database but not on disk: hls_dir was moved or deleted.
		s.log.Warn("transcoded song is missing on disk; run transcode", "song_id", stream.SongID, "err", err)
		http.Error(w, "Song not found", http.StatusNotFound)
		return
	}

	// One token covers the key and every chunk of this playlist.
	token := s.media.Sign(auth.PurposeHLS, stream.SongID, me.ID, mediaTokenTTL)
	body, err := hls.RewriteMediaPlaylist(stored, "key?t="+token, func(chunk string) string {
		return fmt.Sprintf("/hls/%d/%d/%s?t=%s", stream.SongID, kbps, chunk, token)
	})
	if err != nil {
		s.serverError(w, "Could not read playlist", err)
		return
	}
	writePlaylist(w, body)
}

// handleHLSKey sends the AES key. It's the one thing that turns chunks into
// music, so it needs everything: a live login, an active account, and a
// token issued to this same user for this same song.
func (s *Server) handleHLSKey(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	stream, ok := s.songStream(w, r)
	if !ok {
		return
	}
	userID, err := s.media.Verify(auth.PurposeHLS, r.URL.Query().Get("t"), stream.SongID)
	if err != nil || userID != me.ID {
		http.Error(w, "Invalid or expired link", http.StatusForbidden)
		return
	}
	// The key is what starts a song: a free listener due an ad waits here.
	if !s.allowSong(w, me, stream.SongID) {
		return
	}
	// No ":" in the key, so the limiter uses the whole string as the client.
	if allowed, wait := s.keyLimiter.Allow("user-" + strconv.FormatInt(me.ID, 10)); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "Too many requests", http.StatusTooManyRequests)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(stream.Key)
}

// handleHLSChunk sends one encrypted chunk. It's public (no login cookie
// needed) and checked by the token alone: the chunk is useless without the
// key, so the token only has to stop links working for ever.
func (s *Server) handleHLSChunk(w http.ResponseWriter, r *http.Request) {
	songID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || !validID(songID) {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	if _, err := s.media.Verify(auth.PurposeHLS, r.URL.Query().Get("t"), songID); err != nil {
		http.Error(w, "Invalid or expired link", http.StatusForbidden)
		return
	}
	stream, ok := s.songStream(w, r)
	if !ok {
		return
	}
	kbps, err := strconv.Atoi(r.PathValue("kbps"))
	if err != nil || !stream.HasLevel(kbps) {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	path, err := hls.ChunkPath(s.hlsDir, stream.ContentHash, kbps, r.PathValue("chunk"))
	if err != nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.Error(w, "Not found", http.StatusNotFound)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		s.serverError(w, "Could not read chunk", err)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t") // MPEG-TS, even for audio-only
	w.Header().Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", stat.ModTime(), file)
}
