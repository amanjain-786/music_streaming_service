package server

// Cover art for the Now playing screen.
//
//   GET /api/songs/{id}/cover   the picture embedded in the song file, as JPEG
//
// The picture is pulled out with ffmpeg the first time anyone asks, then
// served from disk (see internal/cover). Songs without a picture, and videos,
// answer 404, and the page shows a plain record label instead.

import (
	"errors"
	"net/http"

	"musicstream/internal/cover"
	"musicstream/internal/store"
)

// coverJobs is how many ffmpeg processes may extract covers at once.
const coverJobs = 2

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	// Any logged-in user, paused ones too: a picture isn't playback.
	if _, ok := requireUser(w, r); !ok {
		return
	}
	songID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	source, hash, err := s.store.SongSource(r.Context(), songID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Song not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.serverError(w, "look up song", err)
		return
	}
	path, err := s.covers.Path(r.Context(), hash, source)
	if errors.Is(err, cover.ErrNoCover) {
		// Browsers may remember the "no" for a day; a re-tagged file is rare.
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.Error(w, "No cover art", http.StatusNotFound)
		return
	}
	if err != nil {
		s.serverError(w, "extract cover", err)
		return
	}
	// The cover belongs to the song's content, which never changes for this
	// ID, so the browser can keep it for a year without asking again.
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeFile(w, r, path)
}
