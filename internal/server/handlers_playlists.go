package server

// Playlist endpoints, designed as REST resources: the URL names the thing,
// the HTTP method says what to do with it. The owner is always the logged-in
// user from the session; the client never says whose playlist it is, and
// asking for someone else's playlist looks exactly like asking for one that
// doesn't exist (404), so IDs can't be probed.
//
//   GET    /api/playlists                       the user's playlists, with songs
//   POST   /api/playlists                       {"name": "Road trip"}  -> 201 + playlist
//   DELETE /api/playlists/{id}                  delete a playlist
//   POST   /api/playlists/{id}/songs            {"song_id": 42}        add to the end
//   DELETE /api/playlists/{id}/songs/{songId}   remove one song

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"musicstream/internal/store"
)

type playlistSong struct {
	ID    int64  `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind"` // "audio" or "video"
}

type playlist struct {
	ID    int64          `json:"id"`
	Name  string         `json:"name"`
	Songs []playlistSong `json:"songs"`
}

func (s *Server) handleListPlaylists(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok {
		return
	}
	// Titles come from the catalog. This query finishes before the next one
	// starts (see the single-connection note in store.Open).
	songs, err := s.librarySongs(r.Context())
	if err != nil {
		s.serverError(w, "Could not read catalog", err)
		return
	}
	byID := make(map[int64]Song, len(songs))
	for _, song := range songs {
		byID[song.ID] = song
	}

	rows, err := s.store.Playlists(r.Context(), username)
	if err != nil {
		s.serverError(w, "Could not read playlists", err)
		return
	}
	out := make([]playlist, 0, len(rows)) // [] rather than null in the JSON
	for _, row := range rows {
		p := playlist{ID: row.ID, Name: row.Name, Songs: []playlistSong{}}
		for _, id := range row.SongIDs {
			if song, ok := byID[id]; ok { // skip songs whose file is gone
				p.Songs = append(p.Songs, playlistSong{ID: song.ID, Title: song.Title, Kind: song.Kind})
			}
		}
		out = append(out, p)
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreatePlaylist(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		http.Error(w, "Playlist name must be 1-100 characters", http.StatusBadRequest)
		return
	}
	id, err := s.store.CreatePlaylist(r.Context(), username, name)
	if err != nil {
		s.serverError(w, "Could not create playlist", err)
		return
	}
	s.writeJSON(w, http.StatusCreated, playlist{ID: id, Name: name, Songs: []playlistSong{}})
}

func (s *Server) handleDeletePlaylist(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok {
		return
	}
	playlistID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	err := s.store.DeletePlaylist(r.Context(), username, playlistID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Playlist not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.serverError(w, "Could not delete playlist", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAddToPlaylist(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok {
		return
	}
	playlistID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var body struct {
		SongID int64 `json:"song_id"`
	}
	if !readJSON(w, r, &body) || !s.requireSong(w, r, body.SongID) {
		return
	}
	err := s.store.AddSongToPlaylist(r.Context(), username, playlistID, body.SongID)
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "Playlist not found", http.StatusNotFound)
		return
	}
	if err != nil {
		s.serverError(w, "Could not add song", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleRemoveFromPlaylist(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok {
		return
	}
	playlistID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	songID, ok := pathID(w, r, "songId")
	if !ok {
		return
	}
	if err := s.store.RemoveSongFromPlaylist(r.Context(), username, playlistID, songID); err != nil {
		s.serverError(w, "Could not remove song", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
