package server

// Playlist endpoints. The owner is always the logged-in user from the
// session; the client never says whose playlist it is.
//
//   GET  /playlists          -> all of the user's playlists, with songs
//   POST /playlists/create   -> name
//   POST /playlists/delete   -> playlist_id
//   POST /playlists/add      -> playlist_id, file
//   POST /playlists/remove   -> playlist_id, song_id

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"musicstream/internal/store"
)

type playlistSong struct {
	ID    int64  `json:"id"`
	File  string `json:"file"` // same value as data-file in the page
	Title string `json:"title"`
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
	// Song titles and page paths come from the catalog. This query finishes
	// before the next one starts (see the single-connection note in store.Open).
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
				p.Songs = append(p.Songs, playlistSong{ID: song.ID, File: song.RelPath, Title: song.Title})
			}
		}
		out = append(out, p)
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreatePlaylist(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	name := strings.TrimSpace(r.Form.Get("name"))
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
	if !ok || !parseForm(w, r) {
		return
	}
	id, ok := formID(r, "playlist_id")
	if !ok {
		http.Error(w, "Bad playlist id", http.StatusBadRequest)
		return
	}
	err := s.store.DeletePlaylist(r.Context(), username, id)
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
	if !ok || !parseForm(w, r) {
		return
	}
	playlistID, ok := formID(r, "playlist_id")
	if !ok {
		http.Error(w, "Bad playlist id", http.StatusBadRequest)
		return
	}
	songID, ok := s.songForForm(w, r)
	if !ok {
		return
	}
	err := s.store.AddSongToPlaylist(r.Context(), username, playlistID, songID)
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
	if !ok || !parseForm(w, r) {
		return
	}
	playlistID, ok1 := formID(r, "playlist_id")
	songID, ok2 := formID(r, "song_id")
	if !ok1 || !ok2 {
		http.Error(w, "Bad id", http.StatusBadRequest)
		return
	}
	if err := s.store.RemoveSongFromPlaylist(r.Context(), username, playlistID, songID); err != nil {
		s.serverError(w, "Could not remove song", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
