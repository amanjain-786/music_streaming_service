package server

// Playlist endpoints, designed as REST resources: the URL names the thing,
// the HTTP method says what to do with it. The owner is always the logged-in
// user from the session; the client never says whose playlist it is, and
// asking for someone else's playlist looks exactly like asking for one that
// doesn't exist (404), so IDs can't be probed.
//
//   GET    /api/playlists                       the user's playlists, with songs
//   POST   /api/playlists                       {"name": "Road trip", "song_ids": [4, 9]}  -> 201 + playlist
//                                               (song_ids is optional; "save queue as playlist" uses it)
//   DELETE /api/playlists/{id}                  delete a playlist
//   POST   /api/playlists/{id}/songs            {"song_id": 42}        add to the end
//   DELETE /api/playlists/{id}/songs/{songId}   remove one song

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"musicstream/internal/auth"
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

// requirePlaylists lets only plans with playlists through (free accounts get
// 403). Playlists made before a downgrade stay stored and come back on upgrade.
func (s *Server) requirePlaylists(w http.ResponseWriter, r *http.Request) (auth.Identity, bool) {
	return s.requireFeature(w, r, auth.FeaturePlaylists, "Playlists are a Pro feature")
}

func (s *Server) handleListPlaylists(w http.ResponseWriter, r *http.Request) {
	me, ok := s.requirePlaylists(w, r)
	if !ok {
		return
	}
	byID, err := s.songsByID(r.Context())
	if err != nil {
		s.serverError(w, "Could not read catalog", err)
		return
	}
	rows, err := s.store.Playlists(r.Context(), me.Username)
	if err != nil {
		s.serverError(w, "Could not read playlists", err)
		return
	}
	out := make([]playlist, 0, len(rows)) // [] rather than null in the JSON
	for _, row := range rows {
		out = append(out, playlist{ID: row.ID, Name: row.Name, Songs: availableSongs(byID, row.SongIDs)})
	}
	s.writeJSON(w, http.StatusOK, out)
}

// songsByID maps every available song by ID, for turning stored ID lists
// into titles. The query finishes before the caller's next one starts (see
// the single-connection note in store.Open).
func (s *Server) songsByID(ctx context.Context) (map[int64]Song, error) {
	songs, err := s.librarySongs(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]Song, len(songs))
	for _, song := range songs {
		byID[song.ID] = song
	}
	return byID, nil
}

// availableSongs turns IDs into JSON songs, skipping songs whose file is gone.
func availableSongs(byID map[int64]Song, ids []int64) []playlistSong {
	out := []playlistSong{} // [] rather than null in the JSON
	for _, id := range ids {
		if song, ok := byID[id]; ok {
			out = append(out, playlistSong{ID: song.ID, Title: song.Title, Kind: song.Kind})
		}
	}
	return out
}

// readSongIDs reads a JSON body with a list of song IDs, checking its size
// and that every ID is a valid number. It answers 400/413 itself.
func readSongIDs(w http.ResponseWriter, r *http.Request, dst any, ids func() []int64) bool {
	if !readJSONLimit(w, r, dst, maxListBodyBytes) {
		return false
	}
	list := ids()
	if len(list) > maxListSongs {
		http.Error(w, fmt.Sprintf("At most %d songs", maxListSongs), http.StatusBadRequest)
		return false
	}
	for _, id := range list {
		if !validID(id) {
			http.Error(w, "Invalid song_id", http.StatusBadRequest)
			return false
		}
	}
	return true
}

func (s *Server) handleCreatePlaylist(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePlaylists(w, r); !ok {
		return
	}
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	var body struct {
		Name    string  `json:"name"`
		SongIDs []int64 `json:"song_ids"`
	}
	if !readSongIDs(w, r, &body, func() []int64 { return body.SongIDs }) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		http.Error(w, "Playlist name must be 1-100 characters", http.StatusBadRequest)
		return
	}
	id, err := s.store.CreatePlaylist(r.Context(), me.Username, name, body.SongIDs)
	if errors.Is(err, store.ErrUnknownSong) {
		http.Error(w, "Unknown song", http.StatusBadRequest)
		return
	}
	if err != nil {
		s.serverError(w, "Could not create playlist", err)
		return
	}
	byID, err := s.songsByID(r.Context())
	if err != nil {
		s.serverError(w, "Could not read catalog", err)
		return
	}
	s.writeJSON(w, http.StatusCreated, playlist{ID: id, Name: name, Songs: availableSongs(byID, unique(body.SongIDs))})
}

func (s *Server) handleDeletePlaylist(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requirePlaylists(w, r); !ok {
		return
	}
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	playlistID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	err := s.store.DeletePlaylist(r.Context(), me.Username, playlistID)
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
	if _, ok := s.requirePlaylists(w, r); !ok {
		return
	}
	me, ok := requireActive(w, r)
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
	err := s.store.AddSongToPlaylist(r.Context(), me.Username, playlistID, body.SongID)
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
	if _, ok := s.requirePlaylists(w, r); !ok {
		return
	}
	me, ok := requireActive(w, r)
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
	if err := s.store.RemoveSongFromPlaylist(r.Context(), me.Username, playlistID, songID); err != nil {
		s.serverError(w, "Could not remove song", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// unique keeps the first occurrence of each ID, in order.
func unique(ids []int64) []int64 {
	seen := map[int64]bool{}
	out := []int64{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
