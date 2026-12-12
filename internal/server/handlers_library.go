package server

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"musicstream/internal/catalog"
)

// Song is one row of the library as the page template sees it.
type Song struct {
	ID              int64
	Title           string
	Initial         string
	RelPath         string
	Folder          string
	PlayCount       int // plays by the current user
	GlobalPlayCount int // plays by everyone
	Added           time.Time
	AddedLabel      string
	LastPlayed      time.Time
}

// PlaybackState is the "resume where you left off" data for the page.
type PlaybackState struct {
	SongID        int64
	RelPath       string
	Title         string
	Position      float64
	PositionLabel string
}

type indexPage struct {
	Songs      []Song
	MostPlayed []Song
	Resume     *PlaybackState
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok {
		return
	}
	songs, err := s.librarySongs(r.Context())
	if err != nil {
		s.serverError(w, "Could not read the media catalog", err)
		return
	}
	if err := s.attachPlays(r.Context(), songs, username); err != nil {
		s.serverError(w, "Could not read play counts", err)
		return
	}
	resume, err := s.resumeState(r.Context(), username)
	if err != nil {
		s.serverError(w, "Could not read playback position", err)
		return
	}
	s.render(w, http.StatusOK, "index.html", indexPage{
		Songs:      songs,
		MostPlayed: mostPlayed(songs, 10),
		Resume:     resume,
	})
}

// librarySongs turns the catalog into page rows, newest file first.
func (s *Server) librarySongs(ctx context.Context) ([]Song, error) {
	media, err := s.store.AvailableSongs(ctx)
	if err != nil {
		return nil, err
	}
	songs := make([]Song, 0, len(media))
	for _, item := range media {
		rel := s.mediaRelPath(item.RootPath, item.RelativePath)
		folder := filepath.ToSlash(filepath.Dir(rel))
		if folder == "." {
			folder = ""
		}
		songs = append(songs, Song{
			ID:         item.ID,
			Title:      item.Title,
			Initial:    initial(item.Title),
			RelPath:    rel,
			Folder:     folder,
			Added:      item.ModifiedAt,
			AddedLabel: item.ModifiedAt.Format("02 Jan 2006"),
		})
	}
	return songs, nil
}

// attachPlays fills in play counts. Two small queries plus map lookups are
// much cheaper than one query per song.
func (s *Server) attachPlays(ctx context.Context, songs []Song, username string) error {
	global, err := s.store.GlobalPlayCounts(ctx)
	if err != nil {
		return err
	}
	mine, err := s.store.UserPlayCounts(ctx, username)
	if err != nil {
		return err
	}
	for i := range songs {
		songs[i].GlobalPlayCount = global[songs[i].ID]
		if item, ok := mine[songs[i].ID]; ok {
			songs[i].PlayCount = item.Count
			songs[i].LastPlayed = item.LastPlayed
		}
	}
	return nil
}

// mostPlayed returns up to limit songs the user has played, most plays
// first; ties go to the most recently played.
func mostPlayed(songs []Song, limit int) []Song {
	var out []Song
	for _, song := range songs {
		if song.PlayCount > 0 {
			out = append(out, song)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PlayCount == out[j].PlayCount {
			return out[i].LastPlayed.After(out[j].LastPlayed)
		}
		return out[i].PlayCount > out[j].PlayCount
	})
	return out[:min(len(out), limit)]
}

func (s *Server) resumeState(ctx context.Context, username string) (*PlaybackState, error) {
	state, err := s.store.PlaybackState(ctx, username)
	if err != nil || state == nil {
		return nil, err
	}
	return &PlaybackState{
		SongID:        state.SongID,
		RelPath:       s.mediaRelPath(state.RootPath, state.RelativePath),
		Title:         state.Title,
		Position:      state.Position,
		PositionLabel: formatPosition(state.Position),
	}, nil
}

func initial(title string) string {
	runes := []rune(strings.TrimSpace(title))
	if len(runes) == 0 {
		return "?"
	}
	return string(runes[0])
}

// formatPosition turns seconds into "m:ss".
func formatPosition(position float64) string {
	seconds := int(position)
	return fmt.Sprintf("%d:%02d", seconds/60, seconds%60)
}

// ---------------------------------------------------------------- media

// handleStream sends a media file. http.ServeContent handles Range requests,
// which is what lets the browser seek without downloading the whole file.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	full, err := s.safeMediaPath(r.URL.Query().Get("file"))
	if err != nil {
		http.Error(w, "Media file not found", http.StatusNotFound)
		return
	}
	file, err := os.Open(full)
	if err != nil {
		http.Error(w, "Media file not found", http.StatusNotFound)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		http.Error(w, "Media file not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", catalog.ContentType(full))
	http.ServeContent(w, r, stat.Name(), stat.ModTime(), file)
}

// songForForm resolves the form's "file" field to a catalog song ID.
func (s *Server) songForForm(w http.ResponseWriter, r *http.Request) (int64, bool) {
	fullPath, err := s.safeMediaPath(r.Form.Get("file"))
	if err != nil {
		http.Error(w, "Media file not found", http.StatusNotFound)
		return 0, false
	}
	songID, err := s.store.SongIDForPath(r.Context(), fullPath)
	if err != nil {
		http.Error(w, "Song is not in the catalog", http.StatusNotFound)
		return 0, false
	}
	return songID, true
}

// handlePlayed adds one play for the current user.
func (s *Server) handlePlayed(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	songID, ok := s.songForForm(w, r)
	if !ok {
		return
	}
	if err := s.store.RecordPlay(r.Context(), username, songID); err != nil {
		s.serverError(w, "Could not record play", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProgress saves where the user is in the current song.
func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	username, ok := requireUser(w, r)
	if !ok || !parseForm(w, r) {
		return
	}
	position, err := strconv.ParseFloat(r.Form.Get("position"), 64)
	if err != nil || math.IsNaN(position) || math.IsInf(position, 0) || position < 0 || position > 7*24*60*60 {
		http.Error(w, "Invalid playback position", http.StatusBadRequest)
		return
	}
	songID, ok := s.songForForm(w, r)
	if !ok {
		return
	}
	if err := s.store.SavePlaybackPosition(r.Context(), username, songID, position); err != nil {
		s.serverError(w, "Could not save playback position", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
