package server

// The play queue ("up next"), stored on the server so it survives a reload
// and follows the user to another device.
//
//   GET /api/queue   -> [{"id": 4, "title": "...", "kind": "audio"}, ...]
//   PUT /api/queue   {"song_ids": [4, 9, 2]}  -> 204, replaces the whole queue
//
// PUT with the complete list (not "add"/"remove" calls) keeps it simple and
// idempotent: the page just sends what it shows. The song that is playing
// right now isn't part of the queue; that's the resume point (PUT /api/playback).

import (
	"errors"
	"net/http"

	"musicstream/internal/store"
)

const (
	maxListSongs     = 1000      // songs in one queue or one saved playlist
	maxListBodyBytes = 64 * 1024 // enough for 1000 IDs with room to spare
)

func (s *Server) handleGetQueue(w http.ResponseWriter, r *http.Request) {
	me, ok := requireUser(w, r)
	if !ok {
		return
	}
	byID, err := s.songsByID(r.Context())
	if err != nil {
		s.serverError(w, "Could not read catalog", err)
		return
	}
	ids, err := s.store.Queue(r.Context(), me.ID)
	if err != nil {
		s.serverError(w, "Could not read queue", err)
		return
	}
	// Songs whose file has gone since they were queued are left out.
	s.writeJSON(w, http.StatusOK, availableSongs(byID, ids))
}

func (s *Server) handleSaveQueue(w http.ResponseWriter, r *http.Request) {
	me, ok := requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		SongIDs []int64 `json:"song_ids"`
	}
	if !readSongIDs(w, r, &body, func() []int64 { return body.SongIDs }) {
		return
	}
	err := s.store.ReplaceQueue(r.Context(), me.ID, body.SongIDs)
	if errors.Is(err, store.ErrUnknownSong) {
		http.Error(w, "Unknown song", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.serverError(w, "Could not save queue", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
