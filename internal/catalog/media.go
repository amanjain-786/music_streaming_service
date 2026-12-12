package catalog

import (
	"path/filepath"
	"strings"
)

// mediaTypes is the single source of truth for which files the app handles.
// The scanner, the stream handler and the page template all read from here.
var mediaTypes = map[string]struct {
	contentType string
	video       bool
}{
	".mp3":  {"audio/mpeg", false},
	".flac": {"audio/flac", false},
	".wav":  {"audio/wav", false},
	".m4a":  {"audio/mp4", false},
	".aac":  {"audio/mp4", false},
	".mp4":  {"video/mp4", true},
	".m4v":  {"video/mp4", true},
	".mov":  {"video/quicktime", true},
	".webm": {"video/webm", true},
	".mkv":  {"video/x-matroska", true},
	".avi":  {"video/x-msvideo", true},
	".wmv":  {"video/x-ms-wmv", true},
	".flv":  {"video/x-flv", true},
	".3gp":  {"video/3gpp", true},
}

func extension(filename string) string {
	return strings.ToLower(filepath.Ext(filename))
}

// IsMediaFile reports whether the file has a supported audio or video extension.
func IsMediaFile(filename string) bool {
	_, ok := mediaTypes[extension(filename)]
	return ok
}

// IsVideoFile reports whether the file has a supported video extension.
func IsVideoFile(filename string) bool {
	return mediaTypes[extension(filename)].video
}

// ContentType returns the MIME type to send for a media file.
func ContentType(filename string) string {
	if t, ok := mediaTypes[extension(filename)]; ok {
		return t.contentType
	}
	return "application/octet-stream"
}
