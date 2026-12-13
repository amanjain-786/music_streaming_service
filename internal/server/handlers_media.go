package server

// Streaming and playback endpoints. Every one of them takes a song ID; the
// server looks up the file itself, so a client can never name a path.
//
//   GET  /api/songs/{id}/stream   302 to /file?t=<token>, an expiring link
//   GET  /api/songs/{id}/file     the media file (supports Range for seeking)
//   POST /api/plays               {"song_id": 42}                   +1 play
//   PUT  /api/playback            {"song_id": 42, "position": 81.5} resume point
//
// Direct files are only for videos and songs not transcoded yet. Transcoded
// songs stream as encrypted HLS (handlers_hls.go), and their original file is
// never sent: otherwise the encryption would be pointless.

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"

	"musicstream/internal/auth"
	"musicstream/internal/catalog"
	"musicstream/internal/store"
)

// maxPosition rejects nonsense resume positions (anything past a week).
const maxPosition = 7 * 24 * 60 * 60

// handleStream is the stable URL a <video> tag is given. It answers with a
// redirect to the file under a fresh expiring token, so the URL that
// actually carries the bytes stops working after mediaTokenTTL.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	songID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := s.directFile(w, r, songID); !ok {
		return
	}
	token := s.media.Sign(auth.PurposeFile, songID, me.ID, mediaTokenTTL)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, fmt.Sprintf("/api/songs/%d/file?t=%s", songID, url.QueryEscape(token)), http.StatusFound)
}

// handleFile sends a song's file to the user its token was made for.
// http.ServeContent handles Range requests, which is what lets the browser
// seek without downloading the whole file first.
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	songID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	userID, err := s.media.Verify(auth.PurposeFile, r.URL.Query().Get("t"), songID)
	if err != nil || userID != me.ID {
		http.Error(w, "Invalid or expired link", http.StatusForbidden)
		return
	}
	if !s.allowSong(w, me, songID) { // a free listener due an ad waits here
		return
	}
	filePath, ok := s.directFile(w, r, songID)
	if !ok {
		return
	}

	file, err := os.Open(filePath)
	if err != nil {
		// In the catalog, but deleted or moved since the last scan.
		s.log.Warn("cataloged file is missing; run scan", "song_id", songID, "err", err)
		http.Error(w, "Song not found", http.StatusNotFound)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		s.serverError(w, "Could not read song", err)
		return
	}
	w.Header().Set("Content-Type", catalog.ContentType(filePath))
	w.Header().Set("Cache-Control", "private, no-store")
	// The name is only used for content-type sniffing, which we've already
	// done; passing "" also keeps the real file name out of the response.
	http.ServeContent(w, r, "", stat.ModTime(), file)
}

// directFile returns the path of a song that may be sent as a plain file,
// answering 404 itself for unknown songs and for transcoded songs, which
// are only available as encrypted HLS.
func (s *Server) directFile(w http.ResponseWriter, r *http.Request, songID int64) (string, bool) {
	filePath, err := s.store.SongFile(r.Context(), songID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Song not found", http.StatusNotFound)
		return "", false
	}
	if err != nil {
		s.serverError(w, "Could not look up song", err)
		return "", false
	}
	if !catalog.IsVideoFile(filePath) {
		_, err := s.store.SongStream(r.Context(), songID)
		if err == nil {
			http.Error(w, "This song streams as encrypted HLS only", http.StatusNotFound)
			return "", false
		}
		if !errors.Is(err, store.ErrNotFound) {
			s.serverError(w, "Could not look up song", err)
			return "", false
		}
	}
	return filePath, true
}

// requireSong checks that a song exists and has a file, answering 400/404
// itself when it doesn't.
func (s *Server) requireSong(w http.ResponseWriter, r *http.Request, songID int64) bool {
	if !validID(songID) {
		http.Error(w, "Invalid song_id", http.StatusBadRequest)
		return false
	}
	_, err := s.store.SongFile(r.Context(), songID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Song not found", http.StatusNotFound)
		return false
	}
	if err != nil {
		s.serverError(w, "Could not look up song", err)
		return false
	}
	return true
}

// handleRecordPlay adds one play for the current user.
func (s *Server) handleRecordPlay(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	var body struct {
		SongID int64 `json:"song_id"`
	}
	if !readJSON(w, r, &body) || !s.requireSong(w, r, body.SongID) {
		return
	}
	if err := s.store.RecordPlay(r.Context(), me.Username, body.SongID); err != nil {
		s.serverError(w, "Could not record play", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleSavePlayback saves where the user is in the current song. It's a PUT
// because it replaces the user's one resume point: sending the same request
// twice leaves the same result (it's idempotent), unlike POST /api/plays.
func (s *Server) handleSavePlayback(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	var body struct {
		SongID   int64   `json:"song_id"`
		Position float64 `json:"position"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if math.IsNaN(body.Position) || math.IsInf(body.Position, 0) || body.Position < 0 || body.Position > maxPosition {
		http.Error(w, "Invalid position", http.StatusBadRequest)
		return
	}
	if !s.requireSong(w, r, body.SongID) {
		return
	}
	if err := s.store.SavePlaybackPosition(r.Context(), me.Username, body.SongID, body.Position); err != nil {
		s.serverError(w, "Could not save playback position", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
