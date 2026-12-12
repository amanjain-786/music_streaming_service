package server

import (
	"context"
	"fmt"
	"net/http"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"musicstream/internal/auth"
	"musicstream/internal/catalog"
)

// Song is one row of the library as the page template sees it.
// The page refers to songs only by ID; Folder is shown to the user but never
// sent back to the server.
type Song struct {
	ID              int64
	Title           string
	Initial         string
	Kind            string // "audio" or "video"
	Stream          string // "hls" (encrypted chunks) or "file" (one file, expiring link)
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
	Title         string
	Position      float64
	PositionLabel string
}

type indexPage struct {
	Me         auth.Identity
	Songs      []Song
	MostPlayed []Song
	Resume     *PlaybackState
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	me, ok := requireUser(w, r)
	if !ok {
		return
	}
	songs, err := s.librarySongs(r.Context())
	if err != nil {
		s.serverError(w, "Could not read the media catalog", err)
		return
	}
	if err := s.attachPlays(r.Context(), songs, me.Username); err != nil {
		s.serverError(w, "Could not read play counts", err)
		return
	}
	var resume *PlaybackState
	if me.IsActive() { // a paused user can't play, so don't offer a resume point
		if resume, err = s.resumeState(r.Context(), me.Username); err != nil {
			s.serverError(w, "Could not read playback position", err)
			return
		}
	}
	s.render(w, http.StatusOK, "index.html", indexPage{
		Me:         me,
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
	streamed, err := s.store.StreamedSongs(ctx)
	if err != nil {
		return nil, err
	}
	songs := make([]Song, 0, len(media))
	for _, item := range media {
		kind, stream := mediaKind(item.RelativePath), "file"
		if _, ok := streamed[item.ID]; ok && kind == "audio" {
			stream = "hls"
		}
		songs = append(songs, Song{
			ID:         item.ID,
			Title:      item.Title,
			Initial:    initial(item.Title),
			Kind:       kind,
			Stream:     stream,
			Folder:     s.displayFolder(item.RootPath, item.RelativePath),
			Added:      item.ModifiedAt,
			AddedLabel: item.ModifiedAt.Format("02 Jan 2006"),
		})
	}
	return songs, nil
}

func mediaKind(filename string) string {
	if catalog.IsVideoFile(filename) {
		return "video"
	}
	return "audio"
}

// displayFolder is the folder shown under a song's title, e.g.
// "gaane/sent_to_phone". With several media roots it starts with the root's
// folder name so you can tell them apart. It is display text only.
func (s *Server) displayFolder(root, relativePath string) string {
	dir := path.Dir(filepath.ToSlash(relativePath))
	if dir == "." {
		dir = ""
	}
	if len(s.mediaRoots) <= 1 {
		return dir
	}
	rootName := filepath.Base(filepath.Clean(root))
	if dir == "" {
		return rootName
	}
	return rootName + "/" + dir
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
