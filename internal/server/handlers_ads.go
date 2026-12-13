package server

// Ads for free accounts. The page plays them; the server makes sure they
// were played:
//
//   GET  /api/ads/status       {"due": true|false}: does the next new song need an ad?
//   POST /api/ads/next         -> {"id", "title", "duration" (seconds), "url"}; 409 if no ad is due
//   GET  /api/ads/{id}/file?t= the ad's audio (token made for this user and this ad)
//   POST /api/ads/done         204 once the ad's length has passed; 409 if too soon or none given
//
// The gate itself sits in front of songs: handleHLSKey and handleFile call
// allowSong, which answers 403 {"error":"ad_due"} for a new song while an
// ad is due. So skipping the ad in the page only stops the music.

import (
	"errors"
	"fmt"
	"net/http"
	"os"

	"musicstream/internal/ads"
	"musicstream/internal/auth"
	"musicstream/internal/catalog"
)

// adsApply reports whether this user gets ads at all: ads are configured and
// their plan doesn't include no_ads (admins never get them).
func (s *Server) adsApply(me auth.Identity) bool {
	return len(s.ads) > 0 && !me.Can(auth.FeatureNoAds)
}

// allowSong lets the user start a song unless an ad is due first, in which
// case it answers 403 ad_due itself.
func (s *Server) allowSong(w http.ResponseWriter, me auth.Identity, songID int64) bool {
	if !s.adsApply(me) || s.adGate.Started(me.ID, songID) {
		return true
	}
	s.writeJSON(w, http.StatusForbidden, map[string]string{"error": "ad_due"})
	return false
}

func (s *Server) handleAdStatus(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"due": s.adsApply(me) && s.adGate.Due(me.ID)})
}

func (s *Server) handleNextAd(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	if !s.adsApply(me) || !s.adGate.Due(me.ID) {
		s.writeJSON(w, http.StatusConflict, map[string]string{"error": "no ad due"})
		return
	}
	ad := ads.Pick(s.ads, s.adGate.LastAd(me.ID))
	s.adGate.Issue(me.ID, ad)
	token := s.media.Sign(auth.PurposeAd, ad.ID, me.ID, mediaTokenTTL)
	s.writeJSON(w, http.StatusOK, map[string]any{
		"id":       ad.ID,
		"title":    ad.Title,
		"duration": ad.Duration.Seconds(),
		"url":      fmt.Sprintf("/api/ads/%d/file?t=%s", ad.ID, token),
	})
}

func (s *Server) handleAdFile(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	adID, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	userID, err := s.media.Verify(auth.PurposeAd, r.URL.Query().Get("t"), adID)
	if err != nil || userID != me.ID {
		http.Error(w, "Invalid or expired link", http.StatusForbidden)
		return
	}
	if adID > int64(len(s.ads)) {
		http.Error(w, "Ad not found", http.StatusNotFound)
		return
	}
	ad := s.ads[adID-1]
	file, err := os.Open(ad.Path)
	if err != nil {
		s.log.Warn("ad file is missing", "path", ad.Path, "err", err)
		http.Error(w, "Ad not found", http.StatusNotFound)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		s.serverError(w, "Could not read ad", err)
		return
	}
	w.Header().Set("Content-Type", catalog.ContentType(ad.Path))
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, "", stat.ModTime(), file)
}

func (s *Server) handleAdDone(w http.ResponseWriter, r *http.Request) {
	me, ok := requireActive(w, r)
	if !ok {
		return
	}
	err := s.adGate.Done(me.ID)
	if errors.Is(err, ads.ErrTooSoon) || errors.Is(err, ads.ErrNoAdPending) {
		s.writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
		return
	}
	if err != nil {
		s.serverError(w, "Could not finish the ad", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
