# Ideas for later

These are things we may build some day. None of them is planned yet. Each one says why it was left out, so it's clear what it would cost.

## Player and playlists
- **Previous goes back through what you actually played.** Today Previous plays the song above the current one in the list; with shuffle it already goes back through what shuffle played. A full history would cover songs started from the queue, from playlists and from links too. It needs a history stack and rules for when Previous restarts the current song instead (for example, after 3 s).
- **Playlists: rename and reorder.** Rename is a small `PATCH /api/playlists/{id}`. For reordering by drag and drop, positions need to be unique per playlist, and the whole order can be saved in one PUT, like the queue.
- **Playlist playback context.** Playing a playlist copies its songs into the queue, so "repeat all" doesn't loop the playlist, and the player doesn't show which playlist is playing. A "now playing from: Sunday mix" context would fix both.
- **Undo for removing a song from a playlist** works the same way as Undo for deleting a playlist.
- **Remember volume and mute** per device, like shuffle and repeat.

## Library
- **Metadata from the files:** artist, album, duration and cover art (ID3/MP4 tags via ffprobe at scan time), then sort and browse by artist and album.
- **Search and pagination on the server.** The whole library is in the page today, which is fine for hundreds of songs but not for tens of thousands.
- **Rescan without the command line:** an admin "Rescan" button, or watching the folders (fsnotify).
- **Sort by most played or recently played** in the library, next to the name sort.

## Streaming and data
- **Preload the next song** (its first chunk and key) on fast, unmetered connections only, for gapless starts. Left out because it spends data on songs you may skip.
- **Service worker** to cache the app shell for instant loads. Not offline music, because that would mean storing decryption keys on the device.
- **HTTP/2 over HTTPS**, to multiplex chunk requests over one connection.
- **Brotli or zstd** for another 15–20% off text, pre-compressed at build time.
- **HE-AAC or Opus** for better quality at very low bitrates. Opus needs fMP4 chunks instead of MPEG-TS.
- **Video HLS** with quality levels, so data saver applies to videos too. Transcoding video is CPU-heavy.

## Fun
- More **visualizer styles** (bars, a circle) to pick from in the menu.
- **Play stats:** listening time per week and top songs per month. The data is already in `user_song_plays` (counts only); per-play rows with timestamps would be needed for history.
