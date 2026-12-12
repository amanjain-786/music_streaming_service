package server

// Streaming and playback endpoints. Every one of them takes a song ID; the
// server looks up the file itself, so a client can never name a path.
//
//   GET  /api/songs/{id}/stream   the media file (supports Range for seeking)
//   POST /api/plays               {"song_id": 42}                   +1 play
//   PUT  /api/playback            {"song_id": 42, "position": 81.5} resume point

import (
	"errors"
	"math"
	"net/http"
	"os"

	"musicstream/internal/catalog"
	"musicstream/internal/store"
)

// maxPosition rejects nonsense resume positions (anything past a week).
const maxPosition = 7 * 24 * 60 * 60

// handleStream sends a song's file. http.ServeContent handles Range
// requests, which is what lets the browser seek without downloading the
// whole file first.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireActive(w, r); !ok {
		return
	}
	songID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	filePath, err := s.store.SongFile(r.Context(), songID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Song not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.serverError(w, "Could not look up song", err)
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
	// The name is only used for content-type sniffing, which we've already
	// done; passing "" also keeps the real file name out of the response.
	http.ServeContent(w, r, "", stat.ModTime(), file)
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
