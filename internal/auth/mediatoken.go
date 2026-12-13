package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Media tokens make media URLs expire.
//
// A token is "<userID>.<expiry>.<signature>", where the signature is
// HMAC-SHA256 over the purpose, song ID, user ID and expiry. It is put in the
// query string (?t=...) of chunk, key and file URLs, because a <video> tag or
// an HLS player can't add headers to its own requests.
//
// The server checks it by recomputing the HMAC: no database, no session
// lookup. Changing anything (another song, a later expiry) breaks the
// signature, so a copied URL works only for that song, only until it
// expires.

// Purposes keep a token for one kind of URL from working on another.
const (
	PurposeHLS  = "hls"  // HLS chunks and the HLS key
	PurposeFile = "file" // direct file streams (video, songs not yet transcoded)
	PurposeAd   = "ad"   // ad files for free accounts
)

var (
	ErrMediaTokenInvalid = errors.New("invalid media token")
	ErrMediaTokenExpired = errors.New("media token expired")
)

// MediaSigner signs and checks media tokens.
type MediaSigner struct {
	secret []byte
	now    func() time.Time
}

// NewMediaSigner uses secret (at least 32 random bytes) as the HMAC key.
func NewMediaSigner(secret []byte) *MediaSigner {
	return &MediaSigner{secret: secret, now: time.Now}
}

// Sign returns a token letting userID fetch songID's media for ttl.
func (m *MediaSigner) Sign(purpose string, songID, userID int64, ttl time.Duration) string {
	expires := m.now().Add(ttl).Unix()
	return fmt.Sprintf("%d.%d.%s", userID, expires, m.signature(purpose, songID, userID, expires))
}

// Verify checks a token for songID and returns the user it was issued to.
func (m *MediaSigner) Verify(purpose, token string, songID int64) (int64, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return 0, ErrMediaTokenInvalid
	}
	userID, err1 := strconv.ParseInt(parts[0], 10, 64)
	expires, err2 := strconv.ParseInt(parts[1], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, ErrMediaTokenInvalid
	}
	want := m.signature(purpose, songID, userID, expires)
	if !hmac.Equal([]byte(parts[2]), []byte(want)) {
		return 0, ErrMediaTokenInvalid
	}
	if m.now().Unix() >= expires {
		return 0, ErrMediaTokenExpired
	}
	return userID, nil
}

func (m *MediaSigner) signature(purpose string, songID, userID, expires int64) string {
	mac := hmac.New(sha256.New, m.secret)
	fmt.Fprintf(mac, "%s|%d|%d|%d", purpose, songID, userID, expires)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
