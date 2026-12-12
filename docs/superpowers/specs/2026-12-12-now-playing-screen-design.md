# Now playing screen: design

**Size:** a small change (one phase). Frontend, plus one small server route for cover art.

## Why
The user wants a page that shows only what's playing: a spinning record, cover art when there is some, a new visualizer, and the next song. The project goes on their resume, so the code should be easy to explain.

## Goals
- A full-screen "Now playing" view inside the app. It is **only** opened with a new button in the player bar or the **F** key. Playing a song never opens it.
- Close it with Esc, F, or the ✕ button. The music keeps playing.
- **Songs:** a vinyl record that spins while playing and stops where it is when paused (it doesn't jump back). The cover art is on the label; without art, the label is plain (a letter turning with the record was distracting, so it was removed after review).
- **New visualizer:** frequency bars in a ring around the record, bass at the bottom and treble at the top, mirrored left and right. It uses the analyser the waves already use, and follows the visualizer switch and "reduce motion".
- **Videos:** the video is shown large in the middle instead of the record.
- **Up next:** the title of the song that will play next, which you can click to play it now.
- Title, seek bar and previous / play / next / shuffle / repeat, all connected to the same player state as the bar.

## Non-goals
- No online metadata lookups (decided: not doing it).
- No artist or album tags, and no video-frame covers.
- No separate URL or route for the view.

## Approaches considered
1. **An overlay inside the existing page (chosen).** One `<section>` in `index.html`, opened and closed by `app.js`. It shares the one `<audio>` / `<video>` element, the queue and the analyser, so playback never stops.
2. A separate `/now-playing` page: it would need a second player or a hand-off of playback state. Rejected.
3. Moving the existing player bar into a full-screen layout with CSS only: the video player and the layout code would clash. Rejected.

## Design
- **Next song, worked out once:** split "what plays next" (repeat one → queue → shuffle → list order) into a pure `peekNext()` that returns `{id, title, source}` without playing anything. `playNextTrack()` plays what `peekNext()` returns. The shuffle pick is chosen ahead of time and kept in `state.shuffleNext`, so the up-next line and the real next song always agree. The pick is dropped when the list, the filter, shuffle or the queue changes.
- **Cover art:** `GET /api/songs/{id}/cover`. The first time it is asked for, ffmpeg copies the embedded picture out (`-an -c:v copy` of the `attached_pic` stream) to `<hls_dir>/covers/<content_hash>.jpg`, and that file is served afterwards. With no picture, the route answers 404 once and an empty marker file stops it from asking ffmpeg again. Browsers cache the image for a long time (the name comes from the content hash). Requests need a logged-in user, like every other song route. Pictures are centre-cropped into the circle with CSS `object-fit: cover`.
- **Spinning:** a CSS animation; pausing sets `animation-play-state: paused`, so the record stops where it is. Turned off for "reduce motion".
- **Ring visualizer:** a `<canvas>` behind the record; the waves' animation loop draws the ring instead of the waves while the view is open. Bins are worked out from `context.sampleRate`.
- **Accessibility:** the view is a `role="dialog"` with `aria-modal`, focus moves into it when it opens and back to the button when it closes, and while it is open the keyboard shortcuts keep working.

## Left to the builder
Exact sizes and colours (match the current dark theme), how many bars (about 48–64), and the label artwork.
