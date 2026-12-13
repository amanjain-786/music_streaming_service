/* =====================================================================
   HOW THIS FILE IS ORGANIZED
     1. DOM      every element we touch, looked up once
     2. STATE    the few variables that change over time
     3. HELPERS  small pure functions
     4. LIBRARY  tiles, song rows, search/filter, list/grid view
     5. PLAYER   play a track, progress saving, play counts
     5b. NEXT    shuffle, repeat, what plays after this song
     5c. WAVES   the audio visualizer (waves in the bar, a ring on Now playing)
     5d. NOW PLAYING  the full-screen view: record, cover, up next
     6. QUEUE    add / play next / render the queue panel
     7. DRAWERS  hamburger menu + queue drawer on small screens
     7c. TOASTS  short messages instead of alert()
     8. EVENTS   all addEventListener calls in one place
     8a. KEYS    keyboard shortcuts
     8b. SESSION  token refresh, account status, signed-out handling
     9. START    what runs on page load
   ===================================================================== */

/* ---------------------------------------------------------------------
   1. DOM
   --------------------------------------------------------------------- */
const $ = (id) => document.getElementById(id);

const dom = {
  // media
  audio: $("audio"),
  video: $("video"),
  // player bar
  player: $("player"),
  playerTitle: $("playerTitle"),
  playPause: $("playPause"),
  shuffle: $("shuffle"),
  repeat: $("repeat"),
  previousTrack: $("previousTrack"),
  nextTrack: $("nextTrack"),
  locateCurrent: $("locateCurrent"),
  scrub: $("scrub"),
  curTime: $("curTime"),
  durTime: $("durTime"),
  volume: $("volume"),
  videoSize: $("videoSize"),
  videoSizeValue: $("videoSizeValue"),
  // library
  allSongs: $("allSongs"),
  recentPlayed: $("recentPlayed"),
  search: $("search"),
  sortSongs: $("sortSongs"),
  mediaFilter: $("mediaFilter"),
  listView: $("listView"),
  gridView: $("gridView"),
  savedPlaybackState: $("savedPlaybackState"), // only exists if there is something to resume
  // queue
  queuePanel: $("queuePanel"),
  queueList: $("queueList"),
  queueNowTitle: $("queueNowTitle"),
  queueCount: $("queueCount"),
  queueFab: $("queueFab"),
  clearQueue: $("clearQueue"),
  saveQueue: $("saveQueue"),
  dataSaver: $("dataSaver"),
  dataUsed: $("dataUsed"),
  quality: $("quality"),
  visualizer: $("visualizer"),
  visualizerToggle: $("visualizerToggle"),
  saveQueueForm: $("saveQueueForm"),
  saveQueueName: $("saveQueueName"),
  cancelSaveQueue: $("cancelSaveQueue"),
  closeQueue: $("closeQueue"),
  // drawers
  menuDrawer: $("menuDrawer"),
  menuToggle: $("menuToggle"),
  closeMenu: $("closeMenu"),
  backdrop: $("backdrop"),
  // playlists
  playlistList: $("playlistList"),
  newPlaylistForm: $("newPlaylistForm"),
  newPlaylistName: $("newPlaylistName"),
  playlistPicker: $("playlistPicker"),
  pickerList: $("pickerList"),
  pickerNewForm: $("pickerNewForm"),
  pickerNewName: $("pickerNewName"),
  closePicker: $("closePicker"),
  // messages and help
  toasts: $("toasts"),
  shortcutsDialog: $("shortcutsDialog"),
  openShortcuts: $("openShortcuts"),
  closeShortcuts: $("closeShortcuts"),
  // now playing view
  nowPlaying: $("nowPlaying"),
  openNowPlaying: $("openNowPlaying"),
  closeNowPlaying: $("closeNowPlaying"),
  npStage: $("npStage"),
  npRecord: $("npRecord"),
  npCover: $("npCover"),
  npTitle: $("npTitle"),
  npScrub: $("npScrub"),
  npCurTime: $("npCurTime"),
  npDurTime: $("npDurTime"),
  npPlayPause: $("npPlayPause"),
  npPrevious: $("npPrevious"),
  npNext: $("npNext"),
  npShuffle: $("npShuffle"),
  npRepeat: $("npRepeat"),
  npUpNext: $("npUpNext"),
  ringVisualizer: $("ringVisualizer"),
};

/* ---------------------------------------------------------------------
   2. STATE
   --------------------------------------------------------------------- */
const MIN_VIDEO_WIDTH = 320;
const MAX_VIDEO_WIDTH = 1200;
const DEFAULT_VIDEO_WIDTH = 760;
const AUDIO_PLAYER_WIDTH = 880;

const DATA_SAVER_KEY = "dataSaver"; // localStorage key, see initialDataSaver()
const PLAY_COUNT_SECONDS = 15; // listen this long (or the whole song if shorter) to count a play
const RECENT_LIMIT = 10; // tiles in "Recently played"
const MOST_PLAYED_LIMIT = 25; // songs in the "Most played" playlist
const MOST_PLAYED_ID = "most"; // its id in the playlist drawer (real playlists have numbers)
const MAX_FAILED_IN_A_ROW = 3; // broken songs skipped before giving up

const state = {
  currentId: "", // song ID of the loaded song, as a string ("" = nothing yet)
  activeMedia: dom.audio, // whichever of <audio>/<video> is in use
  hls: null, // the hls.js player while an encrypted song is loaded
  dataSaver: initialDataSaver(), // hold songs at the lowest level (64k)
  bytesStreamed: 0, // HLS chunk bytes downloaded since the page opened
  scrubbing: false, // true while dragging the seek bar
  countArmed: false, // true until the play count for this song is sent
  listened: 0, // seconds actually listened to the current song (seeks don't count)
  lastTime: 0, // currentTime at the previous timeupdate, to measure listening
  failedInARow: 0, // songs that failed to load, one after another
  // Shuffle and repeat are settings of this device, like the volume.
  shuffle: localStorage.getItem("shuffle") === "1",
  repeat: ["all", "one"].includes(localStorage.getItem("repeat")) ? localStorage.getItem("repeat") : "off",
  shuffleSeen: new Set(), // songs already played in this shuffle round
  shuffleHistory: [], // songs shuffle played before this one, for "previous"
  shuffleNext: null, // the song shuffle will play next, chosen ahead: { id, newRound }
  videoWidth: loadSavedVideoWidth(),
  queue: [], // upcoming songs: [{ id, title }, ...]; saved on the server
  queueVersion: 0, // +1 on every change made on this page
  queueSaveTimer: 0, // pending debounced save (0 = none)
  queueSaving: 0, // saves on their way to the server
  openDrawer: null, // "menu" | "queue" | null
  playlists: [], // [{ id, name, songs: [{ id, title, kind }] }] from /api/playlists
  expandedPlaylists: new Set(), // playlist ids that are open in the drawer
  pickerId: "", // song the "add to playlist" dialog is about
  pickerButton: null, // the ♪+ button that opened it (for the ✓ flash)
  adPlaying: false, // true while an ad plays (free plan): songs wait
};

/*
  Data saver is a setting of this device, not of the account (your phone on
  mobile data and your laptop on wifi want different answers), so it lives in
  localStorage. Until you choose, it follows the browser: on when the user
  has asked the browser to save data ("Lite mode", saveData), or when the
  connection is 2G-slow. navigator.connection is Chrome/Edge/Android only;
  elsewhere the default is off.
*/
function initialDataSaver() {
  const saved = localStorage.getItem(DATA_SAVER_KEY);
  if (saved !== null) return saved === "1";
  const connection = navigator.connection;
  return Boolean(connection && (connection.saveData || /(^|-)2g$/.test(connection.effectiveType)));
}

function loadSavedVideoWidth() {
  const saved = Number(localStorage.getItem("videoPlayerWidth"));
  return Number.isFinite(saved) && saved >= MIN_VIDEO_WIDTH
    ? saved
    : DEFAULT_VIDEO_WIDTH;
}

/* ---------------------------------------------------------------------
   3. HELPERS
   --------------------------------------------------------------------- */
/*
  Songs are identified only by their catalog ID (a number, kept as a string
  here because that's what data-song-id attributes hold). The server turns an
  ID into a file; the page never sees or sends a file path.

  library: id -> { title, kind, stream } for every song on the page, built
  once from the rows so code that only has an ID (queue, URL, playlists) can
  look up the title, whether it is a video, and how it streams:
    "hls"   encrypted chunks, played by hls.js (transcoded songs)
    "file"  one file behind an expiring link (videos, songs not transcoded yet)
*/
const library = new Map();

function buildLibraryIndex() {
  dom.allSongs.querySelectorAll(".track").forEach((row, index) => {
    row.dataset.order = String(index); // the server's order (newest first), for "Newest first"
    library.set(row.dataset.songId, {
      title: row.dataset.title,
      kind: row.dataset.kind,
      stream: row.dataset.stream,
    });
  });
}

function isVideo(id) {
  return library.get(String(id))?.kind === "video";
}

function mediaFor(id) {
  return isVideo(id) ? dom.video : dom.audio;
}

function isHls(id) {
  return library.get(String(id))?.stream === "hls";
}

function streamUrl(id) {
  return "/api/songs/" + encodeURIComponent(id) + "/stream";
}

function hlsUrl(id) {
  return "/api/songs/" + encodeURIComponent(id) + "/hls/master.m3u8";
}

// "75" -> "1:15"
function formatTime(value) {
  const total = Math.max(0, Math.floor(Number(value) || 0));
  const minutes = Math.floor(total / 60);
  const seconds = String(total % 60).padStart(2, "0");
  return minutes + ":" + seconds;
}

// Find an element that has data-song-id="<id>", optionally limited by a selector.
function findById(id, selector = "") {
  return document.querySelector(
    selector + '[data-song-id="' + CSS.escape(String(id)) + '"]',
  );
}

function titleFor(id) {
  return library.get(String(id))?.title || "Unknown track";
}

function firstLetter(text) {
  return Array.from((text || "?").trim())[0]?.toUpperCase() || "?";
}

/* ---------------------------------------------------------------------
   4. LIBRARY (tiles, rows, filter, view mode)
   --------------------------------------------------------------------- */

// Adds the thumbnail + round play button to a "Recently played" tile.
function decorateTile(tile) {
  const id = tile.dataset.songId || "";
  if (!id) return;
  const title = tile.dataset.title || "";

  tile.querySelector(".tile-thumb")?.remove();
  tile.title = title;

  const label = document.createElement("div");
  label.className = "thumb-label";
  label.textContent = tile.dataset.kind === "video" ? "VIDEO" : firstLetter(title);

  const playButton = document.createElement("button");
  playButton.className = "disc play-btn";
  playButton.type = "button";
  playButton.dataset.songId = id;
  playButton.dataset.title = title;
  playButton.textContent = "▶";
  playButton.setAttribute("aria-label", "Play " + (title || "track"));

  const thumb = document.createElement("div");
  thumb.className = "tile-thumb";
  thumb.append(label, playButton);
  tile.insertBefore(thumb, tile.firstChild);
}

function decorateAllTiles() {
  document.querySelectorAll(".tile").forEach(decorateTile);
}

// Switch between "list" and "grid". Grid rows get a cover block.
function setLibraryView(view) {
  const grid = view === "grid";
  dom.allSongs.classList.toggle("is-grid", grid);
  dom.listView.setAttribute("aria-pressed", String(!grid));
  dom.gridView.setAttribute("aria-pressed", String(grid));

  dom.allSongs.querySelectorAll(".track").forEach((track) => {
    const existing = track.querySelector(".track-cover");
    if (!grid) {
      existing?.remove();
      return;
    }
    if (existing) return;

    const initial = document.createElement("span");
    initial.className = "track-cover-initial";
    initial.textContent = firstLetter(track.dataset.title);

    const kind = document.createElement("span");
    kind.className = "track-cover-kind";
    kind.textContent = track.dataset.kind === "video" ? "Video" : "Audio";

    const cover = document.createElement("span");
    cover.className = "track-cover";
    cover.append(initial, kind);
    track.insertBefore(cover, track.firstChild);
  });
}

// Hide rows that don't match the search box or the media-type dropdown.
function filterLibrary() {
  const term = dom.search.value.trim().toLowerCase();
  const type = dom.mediaFilter.value;

  dom.allSongs.querySelectorAll(".track").forEach((row) => {
    const text = row.dataset.title.toLowerCase();
    const matchesText = term === "" || text.includes(term);
    const matchesType =
      type === "all" || type === row.dataset.kind;
    row.hidden = !matchesText || !matchesType;
  });
  forgetNext(); // the next song comes from the visible rows
}

/*
  Sorting moves the existing rows around; nothing is fetched again.
  Intl.Collator compares names the way people expect: case doesn't matter,
  and numbers compare as numbers ("Track 2" before "Track 10").
  The order also decides what "next" and "previous" play.
*/
const SORT_KEY = "librarySort";
const nameOrder = new Intl.Collator(undefined, { numeric: true, sensitivity: "base" });
const sorters = {
  added: (a, b) => a.dataset.order - b.dataset.order,
  name: (a, b) => nameOrder.compare(a.dataset.title, b.dataset.title) || a.dataset.order - b.dataset.order,
  "name-desc": (a, b) => nameOrder.compare(b.dataset.title, a.dataset.title) || a.dataset.order - b.dataset.order,
};

function sortLibrary(order) {
  if (!sorters[order]) order = "added";
  dom.sortSongs.value = order;
  [...dom.allSongs.querySelectorAll(".track")]
    .sort(sorters[order])
    .forEach((row) => dom.allSongs.appendChild(row)); // appending an existing node moves it
  forgetNext();
}

// Smooth-scroll the "All songs" list to a song and flash it.
function scrollToSong(id) {
  if (!id) return;
  const row = findById(id, ".track");
  if (!row) return;

  if (row.hidden) {
    dom.search.value = "";
    dom.mediaFilter.value = "all";
    filterLibrary();
  }

  row.scrollIntoView({ behavior: "smooth", block: "center" });

  row.classList.remove("is-located");
  void row.offsetWidth; // restart the animation if clicked twice
  row.classList.add("is-located");
  setTimeout(() => row.classList.remove("is-located"), 1800);
}

// Highlight the current song and sync every play/pause icon.
function syncActive() {
  const { currentId, activeMedia } = state;
  const playing = Boolean(currentId) && !activeMedia.paused;

  document.querySelectorAll(".tile, .track").forEach((el) => {
    const isCurrent = el.dataset.songId === currentId;
    el.classList.toggle("is-active", isCurrent);

    const mark = el.querySelector(".play-btn");
    if (!mark || mark.classList.contains("disc")) return; // tiles keep a plain ▶
    mark.textContent = isCurrent && playing ? "⏸" : "▶";
  });

  dom.playPause.textContent = playing ? "⏸" : "▶";
  renderNowPlaying();
  if ("mediaSession" in navigator) {
    navigator.mediaSession.playbackState = activeMedia.paused
      ? "paused"
      : "playing";
  }
  if (state.adPlaying) paintAd(); // the bar shows the ad, not the paused song
}

// After a play is recorded: +1 on the row, and move the song to the front of
// "Recently played" (at most RECENT_LIMIT tiles). "Most played" is computed
// from the rows, so redrawing the playlists updates it.
function bumpCount(id, title) {
  const now = Date.now();
  const row = findById(id, ".track");
  const count = row?.querySelector(".play-count");
  if (count) count.textContent = String(Number(count.textContent) + 1);
  if (row) row.dataset.playedAt = String(now);

  dom.recentPlayed.querySelector(".empty")?.remove();
  let tile = findById(id, ".tile");
  if (!tile) {
    tile = createTile(id, title, row?.dataset.kind);
    decorateTile(tile);
  }
  tile.dataset.playedAt = String(now);
  dom.recentPlayed.prepend(tile);
  [...dom.recentPlayed.querySelectorAll(".tile")].slice(RECENT_LIMIT).forEach((t) => t.remove());

  paintPlayedAgo();
  syncActive();
  renderPlaylists();
}

// "Just now", "5 min ago", "3 h ago", "Yesterday", "4 days ago", "12 Dec"
function timeAgo(ms) {
  if (!ms) return "";
  const minutes = Math.floor((Date.now() - ms) / 60000);
  if (minutes < 1) return "Just now";
  if (minutes < 60) return minutes + " min ago";
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return hours + " h ago";
  const days = Math.floor(hours / 24);
  if (days === 1) return "Yesterday";
  if (days < 7) return days + " days ago";
  return new Date(ms).toLocaleDateString(undefined, { day: "numeric", month: "short" });
}

function paintPlayedAgo() {
  dom.recentPlayed.querySelectorAll(".tile").forEach((tile) => {
    const label = tile.querySelector(".played-ago");
    if (label) label.textContent = timeAgo(Number(tile.dataset.playedAt));
  });
}

function createTile(id, title, kind) {
  const tile = document.createElement("article");
  tile.className = "tile";
  tile.dataset.songId = id;
  tile.dataset.kind = kind || "audio";
  tile.dataset.title = title;
  tile.title = title;

  const nameText = document.createElement("span");
  nameText.className = "tile-title-text";
  nameText.textContent = title;
  const name = document.createElement("div");
  name.className = "tile-title";
  name.appendChild(nameText);

  const meta = document.createElement("div");
  meta.className = "meta played-ago";

  const copy = document.createElement("div");
  copy.className = "tile-copy";
  copy.append(name, meta);
  tile.append(copy);
  return tile;
}

/* ---------------------------------------------------------------------
   5. PLAYER
   --------------------------------------------------------------------- */

function setVideoWidth(value, save = true) {
  const width = Math.min(
    MAX_VIDEO_WIDTH,
    Math.max(MIN_VIDEO_WIDTH, Number(value) || DEFAULT_VIDEO_WIDTH),
  );
  dom.videoSize.value = String(width);
  dom.videoSizeValue.value = `${width} px`;
  dom.player.style.setProperty("--player-width", `${width}px`);
  if (save) {
    state.videoWidth = width;
    localStorage.setItem("videoPlayerWidth", String(width));
  }
}

/*
  Main entry point for playing something.
    - Same song as now  -> toggle play/pause.
    - Different song    -> stop the old one, load and play the new one.
  options:
    fromHistory  true when the URL already has ?song=<id> (skips pushState)
    startAt      seconds to jump to once metadata has loaded
    startPaused  load the song but don't start it (used for "resume")
*/
function playTrack(id, title, options = {}) {
  const { fromHistory = false, startAt = 0, startPaused = false, adChecked = false } = options;
  if (!id) return;
  if (isPaused) {
    nudgePausedBanner(); // a paused account can browse but not play
    return;
  }
  if (state.adPlaying) {
    showToast("The music continues after the ad.");
    return;
  }
  id = String(id);

  const media = mediaFor(id);
  const displayTitle = title || titleFor(id);

  if (state.currentId === id && media.src) {
    if (media.paused) media.play().catch(() => {});
    else media.pause();
    syncActive();
    return;
  }

  // Free plan: ask the server first whether an ad is due, and play it
  // before this song. (The server refuses the song anyway until then.)
  if (hasAds && !adChecked && !startPaused) {
    adIsDue().then((due) => {
      if (due) playAd(() => playTrack(id, title, { ...options, adChecked: true }));
      else playTrack(id, title, { ...options, adChecked: true });
    });
    return;
  }

  stopCurrentMedia();
  state.activeMedia = media;
  state.currentId = id;
  state.shuffleSeen.add(id);
  state.shuffleNext = null; // a new song: choose what follows it again
  armPlayCount();

  loadSource(media, id, startAt, startPaused);
  showPlayer(id, displayTitle);
  updateMediaSession(displayTitle);
  if (!fromHistory) pushSongToUrl(id);
  renderQueue();

  if (startPaused) {
    // A plain element needs load() to fetch metadata while paused; hls.js
    // is already loading, and load() would cut it off from the element.
    if (!state.hls) media.load();
    syncActive();
    return;
  }
  media.play().catch((err) => {
    // NotAllowedError: the browser wants a click first (autoplay rules).
    // Loading errors arrive as the element's "error" event instead.
    console.error("Playback error:", err);
    syncActive();
  });
}

// Play the loaded song again from the start, counting it as a new play.
function replayCurrent() {
  const media = state.activeMedia;
  if (!state.currentId || !media.src || state.adPlaying) return;
  armPlayCount();
  media.currentTime = 0;
  media.play().catch(() => syncActive());
}

// Play a song, or restart it if it's the one already loaded (playTrack
// would just pause it).
function startSong(id, title) {
  if (String(id) === state.currentId && state.activeMedia.src) replayCurrent();
  else playTrack(id, title);
}

function stopCurrentMedia() {
  dom.audio.pause();
  dom.video.pause();
  if (state.currentId && state.activeMedia.src) savePlaybackProgress();
  destroyHls();
  dom.quality.hidden = true;
  dom.audio.src = "";
  dom.video.src = "";
  delete dom.audio.dataset.songId;
  delete dom.video.dataset.songId;
}

/*
  Load a song into <audio>/<video>. Two ways, decided by the server (data-stream):

  - HLS (transcoded songs): hls.js downloads the playlist, the AES key and the
    encrypted 6-second chunks, decrypts each chunk in the browser (WebCrypto),
    and feeds the audio to the element through Media Source Extensions. The
    network tab only ever shows encrypted .ts chunks. Safari can play HLS
    natively, so if hls.js can't run there we hand it the playlist directly.
  - File (videos, songs not transcoded yet): the element loads the file
    itself, through a link that expires.
*/
function loadSource(media, id, startAt, startPaused) {
  if (startPaused) media.preload = "metadata";
  media.dataset.songId = id; // which song this element is loaded with

  if (isHls(id) && window.Hls?.isSupported()) {
    const ahead = bufferAhead();
    const hls = new Hls({
      startPosition: startAt > 0 ? startAt : -1, // -1 = from the start
      // Buffer about 30s ahead (15s with data saver): enough to ride out a
      // slow patch without downloading the whole song up front, so skipping
      // a song wastes at most that much. Both settings are needed: hls.js
      // treats maxBufferLength as a minimum and, for low bitrates like audio,
      // keeps going up to maxMaxBufferLength (default 600s, a whole song).
      maxBufferLength: ahead,
      maxMaxBufferLength: ahead,
      // Which level to start on: the lowest with data saver; otherwise let
      // hls.js guess from its bandwidth estimate (-1) and adapt from there.
      startLevel: state.dataSaver ? 0 : -1,
    });
    state.hls = hls;
    hls.on(Hls.Events.MANIFEST_PARSED, () => applyDataSaver(hls));
    hls.on(Hls.Events.LEVEL_SWITCHED, (_event, data) => showQuality(hls.levels[data.level]));
    hls.on(Hls.Events.FRAG_LOADED, (_event, data) => countBytes(data.frag.stats.loaded));
    hls.on(Hls.Events.ERROR, (_event, data) => {
      // hls.js retries small hiccups itself; "fatal" means it has given up
      // (an expired link, a removed account, a missing song).
      if (data.fatal && state.hls === hls) handleMediaError(media);
    });
    hls.attachMedia(media);
    hls.loadSource(hlsUrl(id));
    return;
  }

  if (startAt > 0) {
    media.addEventListener(
      "loadedmetadata",
      () => {
        if (state.currentId !== id || !Number.isFinite(media.duration)) return;
        media.currentTime = Math.min(startAt, Math.max(0, media.duration - 0.1));
      },
      { once: true },
    );
  }
  showQuality(null, isVideo(id) ? "Video" : isHls(id) ? "Auto" : "Original");
  const nativeHls = isHls(id) && media.canPlayType("application/vnd.apple.mpegurl");
  if (isHls(id) && !nativeHls) {
    console.error("This browser can't play HLS");
    return;
  }
  media.src = nativeHls ? hlsUrl(id) : streamUrl(id);
}

/*
  Data saver with hls.js:
    autoLevelCapping = 0   adaptive bitrate may only choose level 0 (64k);
                           -1 removes the cap again
    nextLevel = 0          switch down at the next chunk, without waiting for
                           the bandwidth estimate to decide
  Levels are listed lowest first in our master playlist, so 0 is always 64k.
*/
function applyDataSaver(hls) {
  hls.autoLevelCapping = state.dataSaver ? 0 : -1;
  hls.config.maxBufferLength = hls.config.maxMaxBufferLength = bufferAhead();
  if (state.dataSaver && hls.currentLevel > 0) hls.nextLevel = 0;
  if (!state.dataSaver) hls.nextLevel = -1; // back to automatic
}

// Seconds of audio to keep downloaded ahead of the playhead.
function bufferAhead() {
  return state.dataSaver ? 15 : 30;
}

function setDataSaver(on) {
  state.dataSaver = on;
  dom.dataSaver.checked = on;
  if (state.hls) applyDataSaver(state.hls);
}

// The badge next to the title: "64 kbps", "128 kbps"..., or a word for
// non-HLS media. BANDWIDTH in our master playlist is kbps x 1100.
function showQuality(level, text) {
  if (level) text = Math.round(level.bitrate / 1100) + " kbps";
  dom.quality.textContent = text;
  dom.quality.hidden = false;
  dom.quality.classList.toggle("is-saver", Boolean(level) && state.dataSaver);
}

function countBytes(bytes) {
  state.bytesStreamed += bytes || 0;
  dom.dataUsed.textContent =
    "Streamed this session: " + (state.bytesStreamed / 1e6).toFixed(1) + " MB";
}

// Stop hls.js and let go of the element (also clears its src).
function destroyHls() {
  if (!state.hls) return;
  const hls = state.hls;
  state.hls = null;
  hls.destroy();
}

function showPlayer(id, title) {
  dom.player.classList.remove("is-video");
  if (isVideo(id)) {
    dom.player.classList.add("is-video");
    setVideoWidth(state.videoWidth, false);
  } else {
    dom.player.style.setProperty("--player-width", AUDIO_PLAYER_WIDTH + "px");
  }
  dom.player.classList.add("is-open");
  dom.playerTitle.textContent = title;
  renderNowPlaying();
}

function updateMediaSession(title) {
  if (!("mediaSession" in navigator) || typeof MediaMetadata === "undefined") {
    return;
  }
  navigator.mediaSession.metadata = new MediaMetadata({
    title,
    artist: "My Music",
    album: "Personal Library",
  });
}

function pushSongToUrl(id) {
  const search = "?" + new URLSearchParams({ song: id }).toString();
  if (location.search !== search) history.pushState({ id }, "", "/" + search);
}

// Send a JSON request. Returns a promise of the Response.
// Normal requests go through authFetch (refresh on 401, status checks).
// keepalive requests are sent while the page is closing, so they skip that.
function sendJSON(method, url, body, { keepalive = false } = {}) {
  const options = {
    method,
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  };
  if (keepalive) {
    // lets the request finish even while the page is closing
    return fetch(url, { ...options, credentials: "same-origin", keepalive: true });
  }
  return authFetch(url, options);
}

// Tell the server where we are in the song (also called every 5s while playing).
function savePlaybackProgress(keepalive = false) {
  const { currentId, activeMedia } = state;
  if (!currentId || !activeMedia.src || !Number.isFinite(activeMedia.currentTime)) {
    return;
  }
  const request = sendJSON(
    "PUT",
    "/api/playback",
    { song_id: Number(currentId), position: activeMedia.currentTime },
    { keepalive },
  );
  if (keepalive) return;
  request
    .then((response) => {
      if (!response.ok) console.error("Could not save playback position:", response.status);
    })
    .catch((err) => console.error("Could not save playback position:", err));
}

/*
  When does a play count? After PLAY_COUNT_SECONDS (15 s) of actual listening,
  or the whole song if it's shorter. Starting a song and skipping it at once
  shouldn't make it "most played". Listening is measured from timeupdate
  events (about 4 a second): only small forward steps while playing are
  added up, so seeking ahead doesn't count as listening.
*/
function armPlayCount() {
  state.countArmed = true;
  state.listened = 0;
  state.lastTime = 0;
}

function trackListening(media) {
  if (media !== state.activeMedia || !state.countArmed) return;
  const now = media.currentTime;
  const step = now - state.lastTime;
  state.lastTime = now;
  if (media.paused || media.seeking || step <= 0 || step > 1.5) return; // a seek, not listening
  state.listened += step;
  if (state.listened >= playThreshold(media)) recordPlay(media);
}

function playThreshold(media) {
  const duration = media.duration;
  // timeupdate stops a little before the very end, hence the half-second slack
  return Number.isFinite(duration) && duration > 0
    ? Math.min(PLAY_COUNT_SECONDS, Math.max(0.5, duration - 0.5))
    : PLAY_COUNT_SECONDS;
}

// Send "this song was played" to the server once per song load.
function recordPlay(target, expectedId = state.currentId) {
  if (
    !state.countArmed ||
    !expectedId ||
    expectedId !== state.currentId ||
    !target.src ||
    target.dataset.songId !== expectedId // the element still holds an older song
  ) {
    return;
  }

  state.countArmed = false;
  const id = state.currentId;
  const title = dom.playerTitle.textContent;

  sendJSON("POST", "/api/plays", { song_id: Number(id) })
    .then(async (response) => {
      if (!response.ok) {
        const details = await response.text();
        throw new Error(`/api/plays failed (${response.status}): ${details}`);
      }
      bumpCount(id, title);
    })
    .catch((err) => console.error("Could not record play:", err));
}

/* ---------------------------------------------------------------------
   5b. NEXT: what plays after this song
     1. repeat one, when a song ends: the same song again
     2. the queue, if anything is in it
     3. shuffle on: a random song from the visible list that this shuffle
        round hasn't played yet
     4. otherwise: the next song in the visible list (search, filter and
        sort all apply)
   With repeat all, 3 starts a new round and 4 wraps around at the end.
   --------------------------------------------------------------------- */

// The row before / after the current song in the visible library order
// (-1 or +1), or null at the end of the list (unless repeat all wraps around).
function adjacentRow(direction) {
  const tracks = [...dom.allSongs.querySelectorAll(".track")];
  const count = tracks.length;
  let index = tracks.findIndex((t) => t.dataset.songId === state.currentId);
  if (index < 0) index = direction > 0 ? -1 : count; // nothing loaded: start at an end

  for (let step = 1; step <= count; step++) {
    let i = index + direction * step;
    if (i < 0 || i >= count) {
      if (state.repeat !== "all") return null;
      i = ((i % count) + count) % count;
    }
    if (!tracks[i].hidden) return tracks[i];
  }
  return null;
}

// Previous / next song in the visible library order. Returns false at the end.
function playAdjacentTrack(direction) {
  const row = adjacentRow(direction);
  if (!row) return false;
  startSong(row.dataset.songId, row.dataset.title);
  return true;
}

function visibleTracks() {
  return [...dom.allSongs.querySelectorAll(".track")].filter((t) => !t.hidden);
}

/*
  Shuffle chooses its next song AHEAD of time and keeps the choice in
  state.shuffleNext, so the "Up next" line can show it and Next then plays
  exactly that song. Without this, the screen would show one random song
  and a different random song would play.

  A pick is { id, newRound }: newRound means every song was played in this
  round, so the round starts over (only with repeat all) when it plays.
*/
function chooseShufflePick() {
  const unplayed = (seen) =>
    visibleTracks().filter((t) => t.dataset.songId !== state.currentId && !seen.has(t.dataset.songId));
  let pool = unplayed(state.shuffleSeen);
  let newRound = false;
  if (pool.length === 0) {
    if (state.repeat !== "all") return null; // every song played once: done
    newRound = true;
    pool = unplayed(new Set());
    if (pool.length === 0) {
      // Only the current song is left to choose from: play it again.
      return visibleTracks().length > 0 && state.currentId ? { id: state.currentId, newRound } : null;
    }
  }
  return { id: pool[Math.floor(Math.random() * pool.length)].dataset.songId, newRound };
}

// The kept pick, made now if there is none (or the old one no longer fits).
function shufflePick() {
  const kept = state.shuffleNext;
  const stillVisible = kept && visibleTracks().some((t) => t.dataset.songId === kept.id);
  if (!stillVisible) state.shuffleNext = chooseShufflePick();
  return state.shuffleNext;
}

/*
  peekNext() answers "what plays after this song?" without playing it:
  the queue first, then the shuffle pick, then the next row in the list.
  It is the one place this is decided; playNextTrack() and the "Up next"
  line both ask it, so they can never disagree.
  (Repeat one is handled where a song ends: the Next button always moves on.)
*/
function peekNext() {
  if (state.queue.length > 0) {
    const { id, title } = state.queue[0];
    return { id, title: title || titleFor(id) };
  }
  if (state.shuffle) {
    const pick = shufflePick();
    return pick ? { id: pick.id, title: titleFor(pick.id) } : null;
  }
  const row = adjacentRow(1);
  return row ? { id: row.dataset.songId, title: row.dataset.title } : null;
}

// Throw away the kept shuffle pick and redraw "Up next". Called whenever the
// answer could change: the queue, shuffle, repeat, the list's filter or
// order, or a new song starting.
function forgetNext() {
  state.shuffleNext = null;
  renderUpNext();
}

function playShuffled() {
  const pick = shufflePick();
  state.shuffleNext = null;
  if (!pick) return false;
  if (pick.newRound) state.shuffleSeen.clear(); // start a new round
  if (pick.id === state.currentId) {
    replayCurrent(); // only one song to choose from
    return true;
  }
  if (state.currentId) {
    state.shuffleHistory.push(state.currentId);
    if (state.shuffleHistory.length > 200) state.shuffleHistory.shift();
  }
  startSong(pick.id, titleFor(pick.id));
  return true;
}

// Previous: with shuffle, the song shuffle played before this one;
// otherwise the song above it in the list.
function playPreviousTrack() {
  if (state.adPlaying) {
    showToast("The music continues after the ad.");
    return;
  }
  if (state.shuffle && state.shuffleHistory.length > 0) {
    const id = state.shuffleHistory.pop();
    startSong(id, titleFor(id));
    return;
  }
  playAdjacentTrack(-1);
}

function setShuffle(on) {
  state.shuffle = on;
  localStorage.setItem("shuffle", on ? "1" : "0");
  state.shuffleSeen.clear(); // a new round
  if (state.currentId) state.shuffleSeen.add(state.currentId);
  renderModes();
  forgetNext();
}

// off -> all -> one -> off
function cycleRepeat() {
  state.repeat = { off: "all", all: "one", one: "off" }[state.repeat];
  localStorage.setItem("repeat", state.repeat);
  renderModes();
  forgetNext();
}

const REPEAT_LABELS = { off: "Repeat: off", all: "Repeat: all songs", one: "Repeat: this song" };

function renderModes() {
  dom.shuffle.setAttribute("aria-pressed", String(state.shuffle));
  dom.shuffle.classList.toggle("is-on", state.shuffle);
  dom.shuffle.title = (state.shuffle ? "Shuffle: on" : "Shuffle: off") + " (S)";
  dom.repeat.dataset.mode = state.repeat;
  dom.repeat.classList.toggle("is-on", state.repeat !== "off");
  dom.repeat.setAttribute("aria-label", REPEAT_LABELS[state.repeat]);
  dom.repeat.title = REPEAT_LABELS[state.repeat] + " (R)";
  renderNowPlaying();
}

// Update the seek bar and the two time labels.
function paintTime() {
  const media = state.activeMedia;
  if (!Number.isFinite(media.duration)) return;
  dom.scrub.max = String(media.duration);
  if (!state.scrubbing) dom.scrub.value = String(media.currentTime);
  dom.curTime.textContent = formatTime(media.currentTime);
  dom.durTime.textContent = formatTime(media.duration);
  paintNowPlayingTime();
}

/* ---------------------------------------------------------------------
   5c. WAVES: the audio visualizer
       The Web Audio API can listen to the <audio> element:

         <audio> -> MediaElementSource -> AnalyserNode -> speakers

       The AnalyserNode runs an FFT (Fast Fourier Transform) on the sound
       and tells us, many times a second, how loud each frequency is. We
       split that into bass, mids and treble and let each drive one wave:
       loud bass makes the wide wave swell, hi-hats make the fast one ripple.

       Things to be careful about:
         - An element can be connected only once, and after that its sound
           goes ONLY through the AudioContext. If the context isn't running
           (browsers start it "suspended" until the user clicks something),
           the song would be silent. So we connect only after resume() has
           actually succeeded, and otherwise leave the audio untouched.
         - Old iPhones play HLS natively (no hls.js); routing that through
           Web Audio can go silent, so there we don't connect at all.
         - Drawing stops when the music is paused and the waves have settled,
           and browsers pause requestAnimationFrame in background tabs, so it
           costs nothing when nobody is looking. No network data either.
         - "Reduce motion" in the OS turns it off.
   --------------------------------------------------------------------- */
const VISUALIZER_KEY = "visualizer";
const reducedMotion = window.matchMedia("(prefers-reduced-motion: reduce)");

const waves = {
  on: localStorage.getItem(VISUALIZER_KEY) !== "0" && !reducedMotion.matches,
  context: null, // AudioContext, made on the first play (needs a click)
  analyser: null,
  bins: null, // loudness per frequency, 0-255
  connected: false,
  frame: 0, // requestAnimationFrame id (0 = not drawing)
  levels: [0, 0, 0], // smoothed bass, mid, treble (0-1)
  phase: 0,
  lastTime: 0,
};

// Each wave: which band drives it, how many crests fit across, speed, colour.
// They sit behind the controls, so they're kept faint: background, not show.
const WAVE_SHAPES = [
  { band: 0, crests: 1.2, speed: 0.7, color: "rgba(56, 189, 248, 0.22)", fill: "rgba(2, 132, 199, 0.10)", width: 1.5 },
  { band: 1, crests: 2.1, speed: -1.0, color: "rgba(125, 211, 252, 0.16)", fill: "rgba(125, 211, 252, 0.05)", width: 1.2 },
  { band: 2, crests: 3.4, speed: 1.5, color: "rgba(248, 250, 252, 0.10)", fill: null, width: 1 },
];
const WAVE_HEIGHT = 0.42; // the loudest swell, as a share of half the player's height
// Bass, mids and treble in Hz. They become FFT bins through bandBins(), which
// uses the real sample rate: browsers often run audio at 48 kHz, not 44.1.
const BANDS_HZ = [
  [60, 350], // bass and kick
  [350, 2600], // voice, guitar, most melody
  [2600, 10000], // cymbals, hi-hats, "air"
];

// The ring on the Now playing screen: RING_BARS bars on each side of the
// record, mirrored. Bar 0 (bottom) is the lowest note, the last (top) the
// highest, spread on a log scale like a piano keyboard: every octave gets the
// same number of bars, so the bass isn't squeezed into the first two.
const RING_BARS = 56;
const RING_LOW_HZ = 60;
const RING_HIGH_HZ = 12000;
// Decibel range the ring shows: quieter than RING_MIN_DB is an empty bar.
// (getByteFrequencyData tops out at -30 dB, which every loud, mastered track
// passes in almost every band; that made the ring a full circle on rap.)
const RING_MIN_DB = -85;
const RING_MAX_DB = -10;
const ring = {
  levels: new Float32Array(RING_BARS), // what's drawn, 0-1
  average: new Float32Array(RING_BARS), // each bar's recent loudness (~1 s)
  peak: new Float32Array(RING_BARS), // each bar's recent peak, sinking slowly
  raw: new Float32Array(RING_BARS), // this frame's loudness per bar, 0-1
  db: null, // Float32Array of dB per FFT bin, made on first use
};

// The FFT bin range [from, to) that covers fromHz-toHz. A bin is
// sampleRate / fftSize Hz wide (about 23 Hz at 48 kHz with fftSize 2048).
function bandBins(fromHz, toHz) {
  const binHz = waves.context.sampleRate / waves.analyser.fftSize;
  const last = waves.analyser.frequencyBinCount;
  const from = Math.min(last - 1, Math.max(1, Math.floor(fromHz / binHz)));
  const to = Math.min(last, Math.max(from + 1, Math.ceil(toHz / binHz)));
  return [from, to];
}

function canShowWaves() {
  return waves.on && state.activeMedia === dom.audio && Boolean(window.AudioContext);
}

// Called on every "play" of the audio element (a click started it, so the
// AudioContext is allowed to start).
async function connectWaves() {
  if (!canShowWaves() || waves.connected) {
    startWaves();
    return;
  }
  if (!window.Hls?.isSupported()) return; // native HLS (old iOS): leave the audio alone
  try {
    waves.context ||= new AudioContext();
    await waves.context.resume();
    if (waves.context.state !== "running" || waves.connected) return;
    const source = waves.context.createMediaElementSource(dom.audio);
    const analyser = waves.context.createAnalyser();
    analyser.fftSize = 2048; // 1024 frequency bins, fine enough for the ring's low notes
    analyser.smoothingTimeConstant = 0.8; // calmer, less jittery levels
    source.connect(analyser);
    analyser.connect(waves.context.destination); // keep the sound going to the speakers
    waves.analyser = analyser;
    waves.bins = new Uint8Array(analyser.frequencyBinCount);
    waves.connected = true;
    startWaves();
  } catch (err) {
    console.error("Visualizer unavailable:", err); // the music plays on without it
  }
}

function startWaves() {
  const show = canShowWaves() && waves.connected;
  dom.visualizer.hidden = !show || ringMode();
  dom.ringVisualizer.hidden = !show || !ringMode();
  if (show && !waves.frame) {
    waves.lastTime = performance.now();
    waves.frame = requestAnimationFrame(drawVisualizer);
  }
}

function setWaves(on) {
  waves.on = on;
  dom.visualizerToggle.checked = on;
  if (on && !dom.audio.paused) connectWaves();
  else startWaves();
}

function bandLevel([fromHz, toHz]) {
  const [from, to] = bandBins(fromHz, toHz);
  let sum = 0;
  for (let i = from; i < to; i++) sum += waves.bins[i];
  return sum / (to - from) / 255;
}

// Draws one frame of the waves; returns true while there is more to draw.
function drawWaves(now) {
  if (dom.visualizer.hidden) return false;
  const canvas = dom.visualizer;
  const [width, height, ratio] = fitCanvas(canvas);

  const playing = !dom.audio.paused && state.activeMedia === dom.audio;
  if (playing) waves.analyser.getByteFrequencyData(waves.bins);
  // Ease towards the new loudness so the waves swell instead of jumping;
  // paused, the targets are 0 and the waves calm down to a flat line.
  waves.levels = waves.levels.map((level, i) => {
    const target = playing ? bandLevel(BANDS_HZ[i]) : 0;
    return level + (target - level) * 0.18;
  });

  const seconds = Math.min(0.1, (now - waves.lastTime) / 1000);
  waves.lastTime = now;
  const energy = (waves.levels[0] + waves.levels[1] + waves.levels[2]) / 3;
  waves.phase += seconds * (playing ? 0.5 + energy * 1.5 : 0.2);

  const g = canvas.getContext("2d");
  g.clearRect(0, 0, width, height);
  g.lineCap = "round";
  const middle = height * 0.55; // a little below centre, under the title
  WAVE_SHAPES.forEach((shape) => {
    // A soft base swell while playing, plus the band's loudness (treble is
    // quieter by nature, so it's boosted).
    const level = waves.levels[shape.band] * (shape.band === 2 ? 2.2 : 1);
    const amplitude = middle * WAVE_HEIGHT * Math.min(1, (playing ? 0.08 : 0) + level);
    g.beginPath();
    for (let x = 0; x <= width; x += 3 * ratio) {
      const along = x / width;
      const taper = Math.sin(Math.PI * along); // pinned to the middle at both ends
      const y =
        middle +
        amplitude * taper * Math.sin(along * shape.crests * 2 * Math.PI + waves.phase * shape.speed);
      if (x === 0) g.moveTo(x, y);
      else g.lineTo(x, y);
    }
    g.strokeStyle = shape.color;
    g.lineWidth = shape.width * ratio;
    g.stroke();
    if (shape.fill) {
      // a faint glow under the wave, down to the bottom edge
      g.lineTo(width, height);
      g.lineTo(0, height);
      g.closePath();
      g.fillStyle = shape.fill;
      g.fill();
    }
  });

  // Keep drawing while playing or still settling; stop when flat and paused.
  return playing || energy > 0.002;
}

// The ring is drawn instead of the waves while the Now playing view shows
// the record (the waves sit behind the player bar, which is covered then).
function ringMode() {
  return isNowPlayingOpen() && state.activeMedia === dom.audio;
}

// One animation loop for both pictures; it draws whichever is showing.
function drawVisualizer(now) {
  waves.frame = 0;
  const keepGoing = ringMode() ? drawRing(dom.ringVisualizer) : drawWaves(now);
  if (keepGoing) waves.frame = requestAnimationFrame(drawVisualizer);
}

// Size a canvas's pixels to its CSS size times the screen's pixel ratio, so
// lines stay sharp on high-DPI screens. Returns [width, height, ratio].
function fitCanvas(canvas) {
  const ratio = window.devicePixelRatio || 1;
  const width = Math.round(canvas.clientWidth * ratio);
  const height = Math.round(canvas.clientHeight * ratio);
  if (canvas.width !== width || canvas.height !== height) {
    canvas.width = width;
    canvas.height = height;
  }
  return [width, height, ratio];
}

/*
  Turns this frame's spectrum into a height for each bar (ring.raw, 0-1).
  Raw loudness alone isn't enough: a loud, dense song (rap, EDM) is loud in
  every band at once, so every bar would sit at the top and the ring becomes
  a circle. So each bar has its own automatic gain, like a level meter that
  adjusts itself: it remembers its recent average and its recent peak, and
  its height says where this moment sits between the two. A band that just
  hums along stays mid-height and moves a little; a kick or a snare jumps
  its band to the top. Louder bands get a little more room to grow.
*/
function readRingLevels() {
  const analyser = waves.analyser;
  if (!ring.db || ring.db.length !== analyser.frequencyBinCount) {
    ring.db = new Float32Array(analyser.frequencyBinCount);
  }
  analyser.getFloatFrequencyData(ring.db);

  for (let i = 0; i < RING_BARS; i++) {
    const lowHz = RING_LOW_HZ * (RING_HIGH_HZ / RING_LOW_HZ) ** (i / RING_BARS);
    const highHz = RING_LOW_HZ * (RING_HIGH_HZ / RING_LOW_HZ) ** ((i + 1) / RING_BARS);
    const [from, to] = bandBins(lowHz, highHz);
    let sum = 0;
    for (let b = from; b < to; b++) sum += Math.max(RING_MIN_DB, ring.db[b]); // -Infinity in silence
    // Music gets quieter by about 3 dB per octave going up, so lift each
    // bar by that much to make a "flat" mix look flat.
    const tilt = 3 * Math.log2(Math.sqrt(lowHz * highHz) / RING_LOW_HZ);
    const db = sum / (to - from) + tilt;
    const value = Math.min(1, Math.max(0, (db - RING_MIN_DB) / (RING_MAX_DB - RING_MIN_DB)));

    // The bar's memory: a slow average (~1 s) and a peak that sinks slowly.
    ring.average[i] += (value - ring.average[i]) * 0.02;
    ring.peak[i] = Math.max(value, ring.peak[i] - 0.003);
    const floor = ring.average[i] - 0.08; // a little under the average
    const room = Math.max(0.18, ring.peak[i] - floor); // never divide by ~0
    const position = Math.min(1, Math.max(0, (value - floor) / room));
    ring.raw[i] = position * (0.35 + 0.65 * value);
  }
}

function drawRing(canvas) {
  if (canvas.hidden) return false;
  const [width, height, ratio] = fitCanvas(canvas);
  const playing = !dom.audio.paused;
  if (playing) readRingLevels();

  // Rise fast and fall slowly, like a level meter: beats hit at once, and
  // bars don't flicker on the way down. Paused, everything falls to 0.
  let tallest = 0;
  for (let i = 0; i < RING_BARS; i++) {
    const target = playing ? ring.raw[i] : 0;
    const speed = target > ring.levels[i] ? 0.6 : 0.12;
    ring.levels[i] += (target - ring.levels[i]) * speed;
    tallest = Math.max(tallest, ring.levels[i]);
  }

  const g = canvas.getContext("2d");
  g.clearRect(0, 0, width, height);
  const cx = width / 2;
  const cy = height / 2;
  const radius = Math.min(width, height) / 1.55 / 2; // the record (see .np-stage)
  const inner = radius * 1.05;
  const reach = radius * 0.46; // the loudest bar's length: all the room up to the canvas edge
  const barWidth = ((Math.PI * inner) / RING_BARS) * 0.55;
  g.lineCap = "round";
  g.lineWidth = barWidth;
  for (let i = 0; i < RING_BARS; i++) {
    // ** 0.7 lengthens mid-height bars (0.45 draws as 0.57) and leaves full
    // ones full, so normal listening doesn't look like stubs.
    const length = 2 * ratio + reach * ring.levels[i] ** 0.7;
    // bass at the bottom, treble at the top; colour goes deep blue -> white
    const mix = i / (RING_BARS - 1);
    g.strokeStyle = `rgba(${Math.round(56 + 190 * mix)}, ${Math.round(189 + 60 * mix)}, ${Math.round(248 + 4 * mix)}, ${0.45 + 0.5 * ring.levels[i]})`;
    for (const side of [-1, 1]) {
      const angle = Math.PI / 2 + side * Math.PI * ((i + 0.5) / RING_BARS);
      const cos = Math.cos(angle);
      const sin = Math.sin(angle);
      g.beginPath();
      g.moveTo(cx + cos * inner, cy + sin * inner);
      g.lineTo(cx + cos * (inner + length), cy + sin * (inner + length));
      g.stroke();
    }
  }
  // Keep drawing while playing or until the tallest bar has settled (one
  // tall bar left standing would freeze on screen).
  return playing || tallest > 0.002;
}

/* ---------------------------------------------------------------------
   5d. NOW PLAYING: the full-screen view of the current song
       Opened only by the player-bar button or F; playing a song never
       opens it. It is a view of the same player, not a second player: the
       controls call the same functions as the bar, and a video is moved
       into the view (the same <video> element, so it keeps playing).
   --------------------------------------------------------------------- */
const nowPlaying = {
  opener: null, // the element that had focus, to give focus back on close
  coverFor: null, // the song whose cover the <img> shows or is loading
  scrubbing: false,
};

function isNowPlayingOpen() {
  return !dom.nowPlaying.hidden;
}

function openNowPlaying() {
  if (!state.currentId || isNowPlayingOpen()) return;
  nowPlaying.opener = document.activeElement;
  dom.nowPlaying.hidden = false;
  setPageInert(true);
  renderNowPlaying();
  dom.closeNowPlaying.focus();
  startWaves(); // the visualizer switches from the waves to the ring
}

function closeNowPlaying() {
  if (!isNowPlayingOpen()) return;
  dom.nowPlaying.hidden = true;
  setPageInert(false);
  placeVideo();
  startWaves();
  nowPlaying.opener?.focus?.();
}

function toggleNowPlaying() {
  if (isNowPlayingOpen()) closeNowPlaying();
  else openNowPlaying();
}

// While the view is open, the page behind it can't be clicked or tabbed
// into (that's what aria-modal promises screen readers). The drawers stay
// usable, so Q still opens the queue on top.
function setPageInert(inert) {
  document.body.classList.toggle("np-open", inert);
  document.querySelectorAll(".topbar, .layout, #player, #queueFab").forEach((el) => {
    el.inert = inert;
  });
}

// The video lives in the player bar, and on the stage while the view is
// open. appendChild moves the element without restarting it.
function placeVideo() {
  const onStage = isNowPlayingOpen() && state.activeMedia === dom.video;
  if (onStage && dom.video.parentElement !== dom.npStage) dom.npStage.appendChild(dom.video);
  else if (!onStage && dom.video.parentElement === dom.npStage) dom.audio.after(dom.video);
}

// Show the song's cover on the record label; without one the label stays
// plain (text on a spinning record is distracting). The server answers 404
// for no cover, and <img> then fires error.
function showCover(id) {
  if (nowPlaying.coverFor === id) return;
  nowPlaying.coverFor = id;
  dom.npCover.hidden = true;
  dom.npCover.removeAttribute("src");
  if (!isVideo(id)) dom.npCover.src = "/api/songs/" + encodeURIComponent(id) + "/cover";
}

dom.npCover.addEventListener("load", () => (dom.npCover.hidden = false));
dom.npCover.addEventListener("error", () => (dom.npCover.hidden = true));

// Redraw everything in the view from the player's state. Cheap, so it's
// called from the same places that update the player bar.
function renderNowPlaying() {
  dom.openNowPlaying.disabled = !state.currentId;
  if (!isNowPlayingOpen()) return;
  const id = state.currentId;
  const title = dom.playerTitle.textContent || titleFor(id);
  const video = Boolean(id) && isVideo(id);
  const playing = Boolean(id) && !state.activeMedia.paused;

  dom.nowPlaying.classList.toggle("is-video", video);
  dom.npTitle.textContent = id ? title : "Nothing playing";
  dom.npRecord.classList.toggle("is-spinning", playing && !video);
  dom.npPlayPause.textContent = playing ? "⏸" : "▶";
  if (id) showCover(id);
  placeVideo();

  // shuffle / repeat mirror the bar's buttons
  dom.npShuffle.classList.toggle("is-on", state.shuffle);
  dom.npShuffle.setAttribute("aria-pressed", String(state.shuffle));
  dom.npShuffle.title = dom.shuffle.title;
  dom.npRepeat.dataset.mode = state.repeat;
  dom.npRepeat.classList.toggle("is-on", state.repeat !== "off");
  dom.npRepeat.setAttribute("aria-label", REPEAT_LABELS[state.repeat]);
  dom.npRepeat.title = dom.repeat.title;

  paintNowPlayingTime();
  renderUpNext();
}

function paintNowPlayingTime() {
  if (!isNowPlayingOpen()) return;
  const media = state.activeMedia;
  if (!Number.isFinite(media.duration)) {
    dom.npScrub.max = "0";
    dom.npScrub.value = "0";
    dom.npCurTime.textContent = "0:00";
    dom.npDurTime.textContent = "0:00";
    return;
  }
  dom.npScrub.max = String(media.duration);
  if (!nowPlaying.scrubbing) dom.npScrub.value = String(media.currentTime);
  if (!nowPlaying.scrubbing) dom.npCurTime.textContent = formatTime(media.currentTime);
  dom.npDurTime.textContent = formatTime(media.duration);
}

// "Up next" shows exactly what peekNext() says will play. With repeat one,
// the song that follows is this one again, so it says that instead.
function renderUpNext() {
  if (!isNowPlayingOpen()) return;
  if (state.repeat === "one" && state.currentId) {
    dom.npUpNext.disabled = true;
    dom.npUpNext.textContent = titleFor(state.currentId) + " (on repeat)";
    dom.npUpNext.title = "Repeat one is on: this song plays again";
    return;
  }
  const next = state.currentId ? peekNext() : null;
  dom.npUpNext.disabled = !next;
  dom.npUpNext.textContent = next ? next.title : "Nothing up next";
  dom.npUpNext.title = next ? "Play now: " + next.title : "";
}

/* ---------------------------------------------------------------------
   6. QUEUE
   --------------------------------------------------------------------- */

function addToQueue(id, title) {
  if (!id) return;
  id = String(id);
  if (state.queue.some((item) => item.id === id)) return; // no duplicates

  state.queue.push({ id, title: title || titleFor(id) });
  queueChanged();

  // nothing loaded yet -> start playing right away
  if (!state.currentId) playFromQueue();
}

// Take the first queued song and play it. Returns false if the queue is empty.
function playFromQueue() {
  const next = state.queue.shift();
  if (!next) {
    renderQueue();
    return false;
  }
  queueChanged();

  // startSong restarts the song if it's the one playing now; the replay
  // counts as a play too.
  startSong(next.id, next.title);
  return true;
}

// "Next" = queued song if there is one, otherwise shuffle or the list.
// Returns false when there is nothing more to play.
function playNextTrack() {
  if (state.adPlaying) {
    showToast("The music continues after the ad.");
    return true; // nothing changes: the queue keeps its songs
  }
  if (playFromQueue()) return true;
  if (state.shuffle) return playShuffled();
  return playAdjacentTrack(1);
}

function handleMediaEnded(media) {
  if (media !== state.activeMedia) return;
  trackListening(media); // the last fraction of a short song
  syncActive();
  if (state.repeat === "one") {
    replayCurrent();
    return;
  }
  if (!playNextTrack()) {
    showToast(state.shuffle ? "Shuffle played every song. Turn on repeat to keep going." : "End of the list.");
  }
}

// Draw the queue panel (and the badge on the floating button).
function renderQueue() {
  renderUpNext();
  dom.locateCurrent.disabled = !state.currentId;
  dom.saveQueue.disabled = queueSongIds().length === 0;
  dom.queueCount.textContent = String(state.queue.length);
  dom.queueNowTitle.textContent = state.currentId
    ? dom.playerTitle.textContent || titleFor(state.currentId)
    : "Nothing playing";

  dom.queueList.textContent = "";

  if (state.queue.length === 0) {
    const empty = document.createElement("li");
    empty.className = "queue-empty";
    empty.textContent = "Queue is empty. Press + on a song to add it.";
    dom.queueList.appendChild(empty);
    return;
  }

  state.queue.forEach((item, index) => {
    const li = document.createElement("li");
    li.className = "queue-item";
    li.append(
      queueButton("queue-item-play", "play", index, "▶", "Play " + item.title + " now"),
      queueButton("queue-item-title", "locate", index, item.title, "Show in list: " + item.title),
      queueButton("queue-item-remove", "remove", index, "✕", "Remove " + item.title + " from queue"),
    );
    dom.queueList.appendChild(li);
  });
}

function queueButton(className, action, index, text, label) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = className;
  btn.dataset.action = action;
  btn.dataset.index = String(index);
  btn.textContent = text;
  btn.title = label;
  btn.setAttribute("aria-label", label);
  return btn;
}

// Click on a button inside the queue list (play / locate / remove).
function handleQueueListClick(event) {
  const btn = event.target.closest("button[data-action]");
  if (!btn) return;
  const index = Number(btn.dataset.index);
  const item = state.queue[index];
  if (!item) return;

  switch (btn.dataset.action) {
    case "remove":
      state.queue.splice(index, 1);
      queueChanged();
      break;
    case "play":
      state.queue.splice(index, 1);
      queueChanged();
      playTrack(item.id, item.title);
      break;
    case "locate":
      setDrawer(null); // on phones, close the drawer so the list is visible
      scrollToSong(item.id);
      break;
  }
}

/*
  Saving the queue on the server
  ------------------------------
  Every change calls queueChanged(), which redraws at once and saves a moment
  later (debounced): adding five songs quickly is one request, not five. The
  request is always the whole list (PUT /api/queue), so it doesn't matter if
  one is lost or repeated; the next one carries the full truth.

  Loading: at startup and whenever the tab becomes visible again (you may
  have changed the queue on your phone meanwhile). If the queue was changed
  on this page while the request was on its way, this page's version wins.
*/
const QUEUE_SAVE_DELAY_MS = 800;

function queueChanged() {
  state.queueVersion++;
  renderQueue();
  window.clearTimeout(state.queueSaveTimer);
  state.queueSaveTimer = window.setTimeout(saveQueueNow, QUEUE_SAVE_DELAY_MS);
}

async function saveQueueNow(keepalive = false) {
  window.clearTimeout(state.queueSaveTimer);
  state.queueSaveTimer = 0;
  state.queueSaving++;
  try {
    const response = await sendJSON(
      "PUT",
      "/api/queue",
      { song_ids: state.queue.map((item) => Number(item.id)) },
      { keepalive },
    );
    if (!response.ok) console.error("Could not save the queue:", response.status);
  } catch (err) {
    console.error("Could not save the queue:", err);
  } finally {
    state.queueSaving--;
  }
}

// Leaving or hiding the page: send a pending save now. keepalive lets the
// request finish even if the page is being closed.
function flushQueueSave() {
  if (state.queueSaveTimer) saveQueueNow(true);
}

async function loadQueue() {
  if (state.queueSaveTimer || state.queueSaving) return; // ours is newer
  const version = state.queueVersion;
  let songs;
  try {
    songs = await api("GET", "/api/queue");
  } catch (err) {
    console.error("Could not load the queue:", err);
    return;
  }
  if (version !== state.queueVersion) return; // changed here meanwhile
  state.queue = songs
    .filter((song) => library.has(String(song.id)))
    .map((song) => ({ id: String(song.id), title: song.title }));
  renderQueue();
}

/*
  Save queue as playlist: the song playing now, then everything up next,
  as a new playlist with a name you choose.
*/
function queueSongIds() {
  const ids = state.currentId ? [state.currentId] : [];
  for (const item of state.queue) if (!ids.includes(item.id)) ids.push(item.id);
  return ids;
}

function openSaveQueueForm() {
  dom.saveQueueForm.hidden = false;
  const today = new Date().toLocaleDateString(undefined, { day: "numeric", month: "short" });
  dom.saveQueueName.value = "Queue " + today;
  dom.saveQueueName.focus();
  dom.saveQueueName.select();
}

function closeSaveQueueForm() {
  dom.saveQueueForm.hidden = true;
}

async function saveQueueAsPlaylist(event) {
  event.preventDefault();
  const name = dom.saveQueueName.value.trim();
  const ids = queueSongIds();
  if (!name || ids.length === 0) return;
  const button = dom.saveQueueForm.querySelector('button[type="submit"]');
  button.disabled = true;
  try {
    const playlist = await createPlaylist(name, ids.map(Number));
    closeSaveQueueForm();
    showToast(`Saved "${playlist.name}" with ${playlist.songs.length} song(s).`);
  } catch (err) {
    showToast("Could not save the queue: " + err.message, { error: true });
  } finally {
    button.disabled = false;
  }
}

/* ---------------------------------------------------------------------
   7. DRAWERS (hamburger menu on the right, queue on the left)
   --------------------------------------------------------------------- */
const desktopQuery = window.matchMedia("(min-width: 901px)");

// Only one drawer is open at a time. Pass "menu", "queue" or null (close all).
function setDrawer(name) {
  state.openDrawer = name;
  dom.menuDrawer.classList.toggle("is-open", name === "menu");
  dom.queuePanel.classList.toggle("is-open", name === "queue");
  dom.backdrop.classList.toggle("is-open", name !== null);
  dom.menuToggle.setAttribute("aria-expanded", String(name === "menu"));
  dom.queueFab.setAttribute("aria-expanded", String(name === "queue"));
}

function toggleDrawer(name) {
  setDrawer(state.openDrawer === name ? null : name);
}

/* ---------------------------------------------------------------------
   7b. PLAYLISTS
       Data lives on the server; state.playlists is a copy of it.
       Every change = call the server, then update/reload the copy, then redraw.
   --------------------------------------------------------------------- */

// JSON API call: throws on an error status, returns the parsed body (or null for 204).
async function api(method, url, body) {
  const response = await sendJSON(method, url, body);
  if (!response.ok) throw new Error((await response.text()) || response.status);
  return response.status === 204 ? null : response.json();
}

async function loadPlaylists() {
  try {
    state.playlists = await api("GET", "/api/playlists");
  } catch (err) {
    console.error("Could not load playlists:", err);
  }
  renderPlaylists();
}

async function createPlaylist(name, songIds = []) {
  const playlist = await api("POST", "/api/playlists", { name, song_ids: songIds });
  state.playlists.push(playlist);
  renderPlaylists();
  return playlist;
}

async function deletePlaylist(id) {
  await api("DELETE", "/api/playlists/" + id);
  state.playlists = state.playlists.filter((p) => p.id !== id);
  state.expandedPlaylists.delete(id);
  renderPlaylists();
}

async function addSongToPlaylist(playlistId, songId) {
  await api("POST", "/api/playlists/" + playlistId + "/songs", { song_id: Number(songId) });
  await loadPlaylists();
}

async function removeSongFromPlaylist(playlistId, songId) {
  await api("DELETE", "/api/playlists/" + playlistId + "/songs/" + songId);
  await loadPlaylists();
}

// Play a list of songs: the first starts now, the rest become the queue.
function playSongs(songs) {
  if (songs.length === 0) return;
  state.queue = songs.map(({ id, title }) => ({ id: String(id), title }));
  playFromQueue();
}

function makeButton(className, text, label, data = {}) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = className;
  btn.textContent = text;
  btn.title = label;
  btn.setAttribute("aria-label", label);
  Object.assign(btn.dataset, data);
  return btn;
}

function emptyItem(className, text) {
  const li = document.createElement("li");
  li.className = className;
  li.textContent = text;
  return li;
}

/*
  "Most played" is a playlist nobody has to maintain: your top songs by play
  count (ties: the more recently played first). It isn't stored anywhere; it
  is computed from the play counts already on the page, so it updates the
  moment a play is counted. It can be played and browsed, not edited.
*/
function mostPlayedPlaylist() {
  const songs = [...dom.allSongs.querySelectorAll(".track")]
    .map((row) => ({
      id: row.dataset.songId,
      title: row.dataset.title,
      plays: Number(row.querySelector(".play-count")?.textContent) || 0,
      playedAt: Number(row.dataset.playedAt) || 0,
    }))
    .filter((song) => song.plays > 0)
    .sort((a, b) => b.plays - a.plays || b.playedAt - a.playedAt)
    .slice(0, MOST_PLAYED_LIMIT);
  return { id: MOST_PLAYED_ID, name: "Most played", songs, auto: true };
}

function findPlaylist(id) {
  if (id === MOST_PLAYED_ID) return mostPlayedPlaylist();
  return state.playlists.find((p) => p.id === Number(id));
}

// Draw the playlist list inside the menu drawer: "Most played" first, then
// the user's own playlists.
function renderPlaylists() {
  if (!hasPlaylists) return; // locked on the free plan (lockPlaylists)
  dom.playlistList.textContent = "";
  dom.playlistList.appendChild(playlistItem(mostPlayedPlaylist()));
  if (state.playlists.length === 0) {
    dom.playlistList.appendChild(
      emptyItem("pl-empty", "No playlists of your own yet. Create one above."),
    );
  }
  state.playlists.forEach((playlist) => dom.playlistList.appendChild(playlistItem(playlist)));
}

function playlistItem(playlist) {
  const open = state.expandedPlaylists.has(playlist.id);
  const id = playlist.id;

  const count = document.createElement("span");
  count.className = "pl-count";
  count.textContent = String(playlist.songs.length);

  const play = makeButton("pl-action", "▶", "Play " + playlist.name, { action: "play", id });
  play.disabled = playlist.songs.length === 0;

  const head = document.createElement("div");
  head.className = "pl-head";
  head.append(
    makeButton("pl-name", (open ? "▾ " : "▸ ") + playlist.name, "Show songs in " + playlist.name, { action: "toggle", id }),
    count,
    play,
  );
  if (playlist.auto) {
    const badge = document.createElement("span");
    badge.className = "pl-auto";
    badge.textContent = "auto";
    badge.title = "Made from your play counts; updates by itself";
    head.insertBefore(badge, count);
  } else {
    head.append(makeButton("pl-action", "✕", "Delete " + playlist.name, { action: "delete", id }));
  }

  const li = document.createElement("li");
  li.className = "pl-item" + (playlist.auto ? " is-auto" : "");
  li.appendChild(head);
  if (!open) return li;

  const songs = document.createElement("ol");
  songs.className = "pl-songs";
  if (playlist.songs.length === 0) {
    songs.appendChild(
      emptyItem(
        "pl-empty",
        playlist.auto ? "Songs you listen to will show up here." : "Empty. Use ♪+ on a song to add it.",
      ),
    );
  }
  playlist.songs.forEach((song, index) => {
    const row = document.createElement("li");
    row.className = "pl-song";
    row.append(makeButton("pl-song-title", song.title, "Play " + song.title, { action: "playsong", id, index }));
    if (playlist.auto) {
      const plays = document.createElement("span");
      plays.className = "pl-plays";
      plays.textContent = song.plays + (song.plays === 1 ? " play" : " plays");
      row.append(plays);
    } else {
      row.append(
        makeButton("pl-action", "✕", "Remove " + song.title + " from playlist", { action: "removesong", id, songId: song.id }),
      );
    }
    songs.appendChild(row);
  });
  li.appendChild(songs);
  return li;
}

async function handlePlaylistListClick(event) {
  const btn = event.target.closest("button[data-action]");
  if (!btn) return;
  const playlist = findPlaylist(btn.dataset.id);
  if (!playlist) return;

  try {
    switch (btn.dataset.action) {
      case "toggle":
        if (state.expandedPlaylists.has(playlist.id)) state.expandedPlaylists.delete(playlist.id);
        else state.expandedPlaylists.add(playlist.id);
        renderPlaylists();
        break;
      case "play":
        setDrawer(null);
        playSongs(playlist.songs);
        break;
      case "playsong": // this song and everything after it
        setDrawer(null);
        playSongs(playlist.songs.slice(Number(btn.dataset.index)));
        break;
      case "removesong":
        await removeSongFromPlaylist(playlist.id, Number(btn.dataset.songId));
        break;
      case "delete":
        // No "are you sure?" box: delete at once, and offer Undo, which
        // creates the playlist again with the same name and songs.
        await deletePlaylist(playlist.id);
        showToast(`Deleted "${playlist.name}".`, {
          action: { label: "Undo", run: () => restorePlaylist(playlist) },
        });
        break;
    }
  } catch (err) {
    console.error("Playlist action failed:", err);
    showToast("Something went wrong with that playlist. Please try again.", { error: true });
  }
}

async function restorePlaylist(playlist) {
  try {
    await createPlaylist(playlist.name, playlist.songs.map((song) => song.id));
    showToast(`Restored "${playlist.name}".`);
  } catch (err) {
    console.error("Could not restore playlist:", err);
    showToast("Could not restore the playlist.", { error: true });
  }
}

// ---- "Add to playlist" dialog (opened by the ♪+ button on a song row) ----
function openPlaylistPicker(id, sourceButton) {
  state.pickerId = String(id);
  state.pickerButton = sourceButton;
  dom.pickerNewName.value = "";
  renderPicker();
  dom.playlistPicker.showModal();
}

function renderPicker() {
  dom.pickerList.textContent = "";
  if (state.playlists.length === 0) {
    dom.pickerList.appendChild(
      emptyItem("pl-empty", "No playlists yet. Create one below."),
    );
    return;
  }
  state.playlists.forEach((playlist) => {
    const already = playlist.songs.some((song) => String(song.id) === state.pickerId);
    const btn = makeButton(
      "picker-item",
      playlist.name + (already ? "  ✓" : ""),
      "Add to " + playlist.name,
      { id: playlist.id },
    );
    btn.disabled = already;
    const li = document.createElement("li");
    li.appendChild(btn);
    dom.pickerList.appendChild(li);
  });
}

async function addPickedSong(playlistId) {
  try {
    await addSongToPlaylist(playlistId, state.pickerId);
    dom.playlistPicker.close();
    if (state.pickerButton) flashButton(state.pickerButton);
    const playlist = state.playlists.find((p) => p.id === playlistId);
    if (playlist) showToast(`Added to "${playlist.name}".`);
  } catch (err) {
    console.error("Could not add song to playlist:", err);
    showToast("Could not add the song to that playlist.", { error: true });
  }
}

// Brief "✓" on a small button, then back to its normal label.
function flashButton(btn) {
  if (!btn.dataset.label) btn.dataset.label = btn.textContent;
  btn.textContent = "✓";
  setTimeout(() => (btn.textContent = btn.dataset.label), 800);
}

function initPlaylists() {
  // create from the drawer (an empty playlist is fine)
  dom.newPlaylistForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    if (!hasPlaylists) return explainLockedPlaylists();
    const name = dom.newPlaylistName.value.trim();
    if (!name) return;
    try {
      await createPlaylist(name);
      dom.newPlaylistName.value = "";
    } catch (err) {
      console.error("Could not create playlist:", err);
      showToast("Could not create the playlist.", { error: true });
    }
  });
  dom.playlistList.addEventListener("click", handlePlaylistListClick);

  // dialog
  dom.pickerList.addEventListener("click", (event) => {
    const btn = event.target.closest("button[data-id]");
    if (btn) addPickedSong(Number(btn.dataset.id));
  });
  dom.pickerNewForm.addEventListener("submit", async (event) => {
    event.preventDefault();
    const name = dom.pickerNewName.value.trim();
    if (!name) return;
    try {
      const playlist = await createPlaylist(name);
      await addPickedSong(playlist.id);
    } catch (err) {
      console.error("Could not create playlist:", err);
      showToast("Could not create the playlist.", { error: true });
    }
  });
  dom.closePicker.addEventListener("click", () => dom.playlistPicker.close());
  dom.playlistPicker.addEventListener("click", (event) => {
    if (event.target === dom.playlistPicker) dom.playlistPicker.close(); // click on the dim area
  });

  if (!hasPlaylists) {
    lockPlaylists();
    return;
  }
  loadPlaylists();
}

/*
  Free plan: playlists are locked. The buttons stay visible (so people see
  what Pro adds) but dimmed with a lock, and clicking them explains instead
  of calling the API, which would answer 403 anyway.
*/
function lockPlaylists() {
  document.body.classList.add("no-playlists");
  dom.playlistList.replaceChildren(emptyItem("pl-empty pl-locked", "🔒 Playlists are a Pro feature."));
  dom.newPlaylistName.disabled = true;
  dom.saveQueue.title = "Playlists are a Pro feature";
}

function explainLockedPlaylists() {
  showToast("🔒 Playlists are a Pro feature.");
}

/* ---------------------------------------------------------------------
   7c. TOASTS
       A short message at the top of the screen that goes away by itself.
       Unlike alert(), it doesn't freeze the page or need a click, and it
       can carry one action button ("Undo"). The container is an aria-live
       region, so screen readers announce each message.
   --------------------------------------------------------------------- */
const MAX_TOASTS = 3;

function showToast(text, { error = false, action = null, duration = 4000 } = {}) {
  const toast = document.createElement("div");
  toast.className = "toast" + (error ? " is-error" : "");
  const message = document.createElement("span");
  message.className = "toast-text";
  message.textContent = text;
  toast.append(message);

  const close = () => {
    toast.classList.add("is-leaving");
    window.setTimeout(() => toast.remove(), 200);
  };
  if (action) {
    const button = makeButton("toast-action", action.label, action.label);
    button.addEventListener("click", () => {
      close();
      action.run();
    });
    toast.append(button);
    duration = Math.max(duration, 6000); // time to reach the button
  }
  const dismiss = makeButton("toast-close", "✕", "Dismiss");
  dismiss.addEventListener("click", close);
  toast.append(dismiss);

  dom.toasts.append(toast);
  while (dom.toasts.children.length > MAX_TOASTS) dom.toasts.firstChild.remove();
  window.setTimeout(close, duration);
}

/* ---------------------------------------------------------------------
   8. EVENTS
   --------------------------------------------------------------------- */

// ---- Clicks anywhere on the page: "+" buttons and play-on-click ----
document.body.addEventListener("click", (event) => {
  const playlistBtn = event.target.closest(".playlist-btn");
  if (playlistBtn && !hasPlaylists) {
    explainLockedPlaylists();
    return;
  }
  if (playlistBtn) {
    const source = playlistBtn.closest(".track");
    if (source?.dataset.songId) openPlaylistPicker(source.dataset.songId, playlistBtn);
    return;
  }

  const queueBtn = event.target.closest(".queue-btn");
  if (queueBtn) {
    const source = queueBtn.closest(".track, .tile");
    if (source?.dataset.songId) {
      addToQueue(source.dataset.songId, source.dataset.title);
      flashButton(queueBtn);
    }
    return; // don't fall through to "play this song"
  }

  const source = event.target.closest(".track, .tile");
  if (source?.dataset.songId) playTrack(source.dataset.songId, source.dataset.title);
});

document.addEventListener("keydown", (event) => {
  if (event.key === "Escape") {
    // close the top-most thing: a drawer, then the Now playing view
    if (state.openDrawer) setDrawer(null);
    else closeNowPlaying();
    return;
  }
  // "+" is a <span role="button">, so give it Enter/Space support
  if (event.key !== "Enter" && event.key !== " ") return;
  const queueBtn = event.target.closest?.(".queue-btn, .playlist-btn");
  if (!queueBtn) return;
  event.preventDefault();
  event.stopPropagation();
  queueBtn.click();
});

// ---- Player controls ----
function togglePlayback() {
  const media = state.adPlaying ? adAudio : state.activeMedia;
  if (!media.src) return;
  if (media.paused) media.play().then(syncActive).catch(() => {});
  else media.pause();
  syncActive();
}

dom.playPause.addEventListener("click", togglePlayback);
dom.previousTrack.addEventListener("click", playPreviousTrack);
dom.nextTrack.addEventListener("click", playNextTrack);
dom.shuffle.addEventListener("click", () => setShuffle(!state.shuffle));
dom.repeat.addEventListener("click", cycleRepeat);
dom.locateCurrent.addEventListener("click", () => scrollToSong(state.currentId));

// ---- Now playing view ----
dom.openNowPlaying.addEventListener("click", openNowPlaying);
dom.closeNowPlaying.addEventListener("click", closeNowPlaying);
dom.npPlayPause.addEventListener("click", togglePlayback);
dom.npPrevious.addEventListener("click", playPreviousTrack);
dom.npNext.addEventListener("click", playNextTrack);
dom.npUpNext.addEventListener("click", playNextTrack); // plays exactly the song shown
dom.npShuffle.addEventListener("click", () => setShuffle(!state.shuffle));
dom.npRepeat.addEventListener("click", cycleRepeat);
dom.npScrub.addEventListener("pointerdown", () => (nowPlaying.scrubbing = true));
dom.npScrub.addEventListener("input", () => {
  nowPlaying.scrubbing = true;
  dom.npCurTime.textContent = formatTime(dom.npScrub.value);
});
dom.npScrub.addEventListener("change", () => {
  if (state.activeMedia.src) state.activeMedia.currentTime = Number(dom.npScrub.value);
  nowPlaying.scrubbing = false;
});

function setVolume(value) {
  const volume = Math.min(1, Math.max(0, Number(value)));
  dom.volume.value = String(volume);
  for (const media of [dom.audio, dom.video]) {
    media.volume = volume;
    media.muted = false; // moving the volume unmutes, like every player
  }
}
dom.volume.addEventListener("input", () => setVolume(dom.volume.value));
dom.videoSize.addEventListener("input", () => setVideoWidth(dom.videoSize.value));

dom.scrub.addEventListener("pointerdown", () => (state.scrubbing = true));
dom.scrub.addEventListener("input", () => {
  state.scrubbing = true;
  dom.curTime.textContent = formatTime(dom.scrub.value);
});
dom.scrub.addEventListener("change", () => {
  if (state.activeMedia.src) state.activeMedia.currentTime = Number(dom.scrub.value);
  state.scrubbing = false;
});

// ---- <audio> and <video> events (same handlers for both) ----
[dom.audio, dom.video].forEach((media) => {
  media.addEventListener("playing", () => {
    delete media.dataset.retried; // playing fine again: allow a future retry
    state.failedInARow = 0;
  });
  media.addEventListener("timeupdate", () => {
    paintTime();
    trackListening(media);
  });
  media.addEventListener("loadedmetadata", paintTime);
  media.addEventListener("play", () => {
    if (state.adPlaying) {
      media.pause(); // a song can't start over an ad, whatever started it
      return;
    }
    syncActive();
    if (media === dom.audio) connectWaves();
  });
  media.addEventListener("pause", () => {
    syncActive();
    if (state.activeMedia === media) savePlaybackProgress();
  });
  media.addEventListener("ended", () => handleMediaEnded(media));
  media.addEventListener("error", () => handleMediaError(media));
});

// ---- Headphone / lock-screen controls ----
if ("mediaSession" in navigator) {
  const session = navigator.mediaSession;
  session.setActionHandler("nexttrack", playNextTrack);
  session.setActionHandler("previoustrack", playPreviousTrack);
  session.setActionHandler("play", () => {
    if (state.activeMedia.src) state.activeMedia.play().catch(console.error);
  });
  session.setActionHandler("pause", () => state.activeMedia.pause());
}

// ---- Library controls ----
dom.search.addEventListener("input", filterLibrary);
dom.mediaFilter.addEventListener("change", filterLibrary);
dom.sortSongs.addEventListener("change", () => {
  localStorage.setItem(SORT_KEY, dom.sortSongs.value);
  sortLibrary(dom.sortSongs.value);
});
dom.listView.addEventListener("click", () => setLibraryView("list"));
dom.gridView.addEventListener("click", () => setLibraryView("grid"));

// ---- Queue panel ----
dom.queueList.addEventListener("click", handleQueueListClick);
dom.queueNowTitle.addEventListener("click", () => {
  setDrawer(null);
  scrollToSong(state.currentId);
});
dom.clearQueue.addEventListener("click", () => {
  state.queue.length = 0;
  queueChanged();
});
dom.saveQueue.addEventListener("click", () => (hasPlaylists ? openSaveQueueForm() : explainLockedPlaylists()));
dom.cancelSaveQueue.addEventListener("click", closeSaveQueueForm);
dom.saveQueueForm.addEventListener("submit", saveQueueAsPlaylist);

// ---- Drawers ----
dom.menuToggle.addEventListener("click", () => toggleDrawer("menu"));
dom.closeMenu.addEventListener("click", () => setDrawer(null));
dom.queueFab.addEventListener("click", () => toggleDrawer("queue"));
dom.closeQueue.addEventListener("click", () => setDrawer(null));
dom.backdrop.addEventListener("click", () => setDrawer(null));
// growing the window to desktop width: the queue is a column again, so close its drawer
desktopQuery.addEventListener("change", (e) => {
  if (e.matches && state.openDrawer === "queue") setDrawer(null);
});

// ---- Saving progress and browser history ----
window.setInterval(() => {
  const media = state.activeMedia;
  if (!media.paused && !media.ended) savePlaybackProgress();
}, 5000);
window.addEventListener("pagehide", () => {
  savePlaybackProgress(true);
  flushQueueSave();
});
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") {
    savePlaybackProgress(true);
    flushQueueSave();
  } else {
    loadQueue(); // pick up changes made on another device or tab meanwhile
  }
});
window.addEventListener("popstate", () => {
  const song = new URLSearchParams(location.search).get("song");
  if (!song || !library.has(song)) {
    dom.audio.pause();
    dom.video.pause();
    syncActive();
    return;
  }
  playTrack(song, titleFor(song), { fromHistory: true });
});

/* ---------------------------------------------------------------------
   8a. KEYS: keyboard shortcuts (press ? for the list)
       Ignored while typing in a box, with Ctrl/Cmd/Alt held (those belong
       to the browser), and while a dialog is open.
   --------------------------------------------------------------------- */
function seekBy(seconds) {
  const media = state.activeMedia;
  if (state.adPlaying || !media.src || !Number.isFinite(media.duration)) return;
  media.currentTime = Math.min(Math.max(0, media.currentTime + seconds), Math.max(0, media.duration - 0.1));
  paintTime();
}

function toggleMute() {
  const muted = !dom.audio.muted;
  dom.audio.muted = muted;
  dom.video.muted = muted;
  showToast(muted ? "Muted. Press M again to unmute." : "Sound on.", { duration: 1500 });
}

const shortcuts = {
  " ": togglePlayback,
  k: togglePlayback,
  arrowleft: (e) => seekBy(e.shiftKey ? -30 : -5),
  arrowright: (e) => seekBy(e.shiftKey ? 30 : 5),
  arrowup: () => setVolume(Number(dom.volume.value) + 0.1),
  arrowdown: () => setVolume(Number(dom.volume.value) - 0.1),
  n: playNextTrack,
  p: playPreviousTrack,
  m: toggleMute,
  s: () => {
    setShuffle(!state.shuffle);
    showToast(state.shuffle ? "Shuffle on." : "Shuffle off.", { duration: 1500 });
  },
  r: () => {
    cycleRepeat();
    showToast(REPEAT_LABELS[state.repeat] + ".", { duration: 1500 });
  },
  "/": () => dom.search.focus(),
  q: () => {
    if (!desktopQuery.matches) toggleDrawer("queue"); // on wide screens the queue is always shown
  },
  f: toggleNowPlaying,
  "?": () => dom.shortcutsDialog.showModal(),
};

document.addEventListener("keydown", (event) => {
  if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.altKey) return;
  if (document.querySelector("dialog[open]")) return;
  const key = event.key.toLowerCase();
  const target = event.target;
  if (target.closest?.("input, textarea, select, [contenteditable]")) {
    // sliders still pass on letters; their arrow keys move the slider
    const slider = target.matches?.('input[type="range"]');
    if (!slider || key.startsWith("arrow") || key === " ") return;
  }
  // Space on a focused button presses that button, as it should
  if (key === " " && target.closest?.("button, a, [role='button']")) return;
  const action = shortcuts[key];
  if (!action) return;
  event.preventDefault(); // e.g. Space would scroll the page, / would open quick find
  action(event);
});

dom.openShortcuts.addEventListener("click", () => {
  setDrawer(null);
  dom.shortcutsDialog.showModal();
});
dom.closeShortcuts.addEventListener("click", () => dom.shortcutsDialog.close());
dom.shortcutsDialog.addEventListener("click", (event) => {
  if (event.target === dom.shortcutsDialog) dom.shortcutsDialog.close(); // click on the dim area
});

/* ---------------------------------------------------------------------
   7d. ADS (free plan)
       Every few new songs the server holds the next one back until an ad
       has played (handlers_ads.go). The page plays the ad in its own
       <audio>, with no seeking or skipping, then reports it finished; the
       server accepts that only once the ad's length has really passed.
   --------------------------------------------------------------------- */
const adAudio = new Audio();
let adFinished = null; // what to do once the ad has played

async function adIsDue() {
  try {
    const response = await authFetch("/api/ads/status");
    return response.ok && (await response.json()).due;
  } catch {
    return false; // can't tell: try the song; the server decides
  }
}

async function playAd(then) {
  let ad;
  try {
    ad = await api("POST", "/api/ads/next");
  } catch {
    then(); // no ad due after all (another tab played it): carry on
    return;
  }
  dom.audio.pause();
  dom.video.pause();
  state.adPlaying = true;
  adFinished = then;
  document.body.classList.add("ad-playing");
  dom.player.classList.add("is-open");
  adAudio.volume = dom.audio.volume;
  adAudio.muted = dom.audio.muted;
  adAudio.src = ad.url;
  adAudio.dataset.title = ad.title;
  adAudio.dataset.duration = ad.duration;
  paintAd();
  adAudio.play().catch(() => syncAdButton());
}

// The title shows "Ad · 0:12", counting down.
function paintAd() {
  if (!state.adPlaying) return; // late events after the ad was cleared
  const total = Number(adAudio.dataset.duration) || adAudio.duration || 0;
  const left = Math.max(0, total - adAudio.currentTime);
  const text = "Ad · " + formatTime(left);
  dom.playerTitle.textContent = text;
  if (isNowPlayingOpen()) dom.npTitle.textContent = text;
  syncAdButton();
}

function syncAdButton() {
  if (!state.adPlaying) return;
  const label = adAudio.paused ? "▶" : "⏸";
  dom.playPause.textContent = label;
  dom.npPlayPause.textContent = label;
}

async function finishAd() {
  // Report it heard. "Too soon" can happen if the tab was asleep or the
  // file is a little shorter than its listed length: wait and try again.
  for (let attempt = 0; attempt < 3; attempt++) {
    const response = await authFetch("/api/ads/done", { method: "POST" });
    if (response.ok || response.status !== 409) break;
    const body = await response.json().catch(() => ({}));
    if (body.error !== "the ad hasn't finished yet") break;
    await new Promise((resolve) => setTimeout(resolve, 1500));
  }
  endAd();
}

function endAd() {
  state.adPlaying = false;
  document.body.classList.remove("ad-playing");
  adAudio.removeAttribute("src");
  adAudio.load();
  dom.playerTitle.textContent = state.currentId ? titleFor(state.currentId) : "";
  renderNowPlaying();
  syncActive();
  const then = adFinished;
  adFinished = null;
  if (then) then();
}

adAudio.addEventListener("timeupdate", paintAd);
adAudio.addEventListener("play", syncAdButton);
adAudio.addEventListener("pause", syncAdButton);
adAudio.addEventListener("ended", finishAd);
adAudio.addEventListener("error", () => {
  if (!state.adPlaying || !adAudio.getAttribute("src")) return;
  showToast("Couldn't play the ad. Try again in a moment.", { error: true });
  adFinished = null; // don't start the song: the server would refuse it
  endAd();
});

/* ---------------------------------------------------------------------
   8b. SESSION
       Login gives the browser two HttpOnly cookies this script can't read:
       a 15-minute access token sent with every request, and a 30-day
       refresh token that buys a new access token at /api/auth/refresh.
       This section keeps the access token fresh and reacts when the server
       says the account changed.
   --------------------------------------------------------------------- */
const accountStatus = document.body.dataset.accountStatus; // "active" | "paused"
const isPaused = accountStatus === "paused";
// What the plan includes (free, pro, ultra; admins get everything). The
// server checks every request itself; these only decide what the page shows.
const features = new Set((document.body.dataset.features || "").split(" ").filter(Boolean));
const hasPlaylists = features.has("playlists");
const hasAds = !features.has("no_ads");
const REFRESH_EVERY_MS = 10 * 60 * 1000; // well inside the 15-minute token life
let lastRefresh = 0;
let refreshing = null; // the refresh request in flight, shared by all callers

// Get a new access token. Several callers at once share one request.
function refreshSession() {
  if (!refreshing) {
    refreshing = fetch("/api/auth/refresh", {
      method: "POST",
      credentials: "same-origin",
      headers: { "Content-Type": "application/json" },
      body: "{}",
    })
      .then((response) => {
        if (response.ok) lastRefresh = Date.now();
        checkAccountStatus(response);
        return response.ok;
      })
      .catch(() => false)
      .finally(() => {
        refreshing = null;
      });
  }
  return refreshing;
}

function refreshIfDue() {
  if (Date.now() - lastRefresh >= REFRESH_EVERY_MS) refreshSession();
}

// Every API response carries X-Account-Status. If the admin paused or
// resumed this account since the page was drawn, redraw it.
function checkAccountStatus(response) {
  const status = response.headers.get("X-Account-Status");
  if (status && status !== accountStatus) location.reload();
}

function goToLogin() {
  location.href = "/login?next=" + encodeURIComponent(location.pathname + location.search);
}

// fetch() that survives an expired access token: on 401 it refreshes once and
// retries. If that fails too, the account is gone or signed out, so go to login.
async function authFetch(url, options = {}) {
  const send = () => fetch(url, { credentials: "same-origin", ...options });
  let response = await send();
  if (response.status === 401) {
    if (await refreshSession()) response = await send();
    if (response.status === 401) {
      goToLogin();
      return response;
    }
  }
  checkAccountStatus(response);
  return response;
}

// <audio>/<video> and hls.js load media themselves, so authFetch can't help
// them. When loading fails, ask the server who we are: that refreshes an
// expired session, reloads a paused account, or sends a removed one to
// login. If the session is fine afterwards, reload the song once from where
// it stopped; that also fetches fresh links if the old ones expired (a song
// paused for over an hour).
async function handleMediaError(media) {
  if (media !== state.activeMedia || !state.currentId || (!state.hls && !media.getAttribute("src"))) {
    return; // clearing src on purpose also fires "error"
  }
  const id = state.currentId;
  const resumeAt = media.currentTime;
  const wasPlaying = !media.paused;
  const response = await authFetch("/api/me");
  if (!response.ok || id !== state.currentId) {
    syncActive(); // signed out or paused: authFetch is already dealing with it
    return;
  }
  // Refused because an ad is due (e.g. a song restored paused at page load
  // and then played): play the ad, then load the song again.
  if (hasAds && !state.adPlaying && (await adIsDue())) {
    if (id !== state.currentId) return;
    playAd(() => {
      if (id !== state.currentId) return;
      delete media.dataset.retried;
      destroyHls();
      loadSource(media, id, resumeAt, false);
      media.play().catch(() => syncActive());
    });
    return;
  }
  if (media.dataset.retried === id) {
    skipBrokenSong(id); // the retry failed too: the song itself is the problem
    return;
  }
  media.dataset.retried = id;
  destroyHls();
  loadSource(media, id, resumeAt, !wasPlaying);
  if (wasPlaying) media.play().catch(() => syncActive());
  else syncActive();
}

// A song that won't load (file gone, transcoding broken, server error):
// say so and move on instead of stopping the music. After a few failures in
// a row it's probably the connection, so stop rather than race through the
// whole library.
function skipBrokenSong(id) {
  state.failedInARow++;
  syncActive();
  const title = titleFor(id);
  if (state.failedInARow >= MAX_FAILED_IN_A_ROW) {
    showToast(
      `Couldn't play "${title}". Stopped after ${MAX_FAILED_IN_A_ROW} songs in a row failed. Check your connection.`,
      { error: true, duration: 8000 },
    );
    return;
  }
  showToast(`Couldn't play "${title}". Skipping to the next song.`, { error: true });
  if (state.repeat === "one") return; // repeating a broken song would loop forever
  playNextTrack();
}

function nudgePausedBanner() {
  const banner = document.getElementById("pausedBanner");
  if (!banner) return;
  banner.scrollIntoView({ behavior: "smooth", block: "center" });
  banner.classList.remove("is-nudged");
  void banner.offsetWidth; // restart the animation
  banner.classList.add("is-nudged");
}

// Refresh now (the page may have loaded near the end of a token's life),
// then every 10 minutes, and when the tab comes back after being hidden.
refreshSession();
window.setInterval(refreshIfDue, 60 * 1000);
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "visible") refreshIfDue();
});

/* ---------------------------------------------------------------------
   9. START
   --------------------------------------------------------------------- */
buildLibraryIndex();
sortLibrary(localStorage.getItem(SORT_KEY));
setVideoWidth(state.videoWidth, false);
decorateAllTiles();
paintPlayedAgo();
window.setInterval(paintPlayedAgo, 60 * 1000); // "Just now" -> "1 min ago" ...
renderModes();

dom.visualizerToggle.checked = waves.on;
dom.visualizerToggle.addEventListener("change", () => {
  localStorage.setItem(VISUALIZER_KEY, dom.visualizerToggle.checked ? "1" : "0");
  setWaves(dom.visualizerToggle.checked);
});
reducedMotion.addEventListener("change", () => {
  if (reducedMotion.matches) setWaves(false);
});
renderQueue();
loadQueue();
initPlaylists();

dom.dataSaver.checked = state.dataSaver;
dom.dataSaver.addEventListener("change", () => {
  localStorage.setItem(DATA_SAVER_KEY, dom.dataSaver.checked ? "1" : "0");
  setDataSaver(dom.dataSaver.checked);
});
// Until the user picks a setting, follow the network as it changes.
navigator.connection?.addEventListener("change", () => {
  if (localStorage.getItem(DATA_SAVER_KEY) === null) setDataSaver(initialDataSaver());
});

// What to load when the page opens:
//  - The URL names the same song as the saved resume point: this is a reload
//    (playing a song always puts ?song=<id> in the URL), so resume it where
//    it was, paused.
//  - The URL names a different song: someone opened a link to that song, so
//    play it from the start. Unknown IDs are ignored.
//  - No song in the URL: resume the saved song, paused.
const songFromUrl = new URLSearchParams(location.search).get("song");
const resume = dom.savedPlaybackState?.dataset; // { songId, title, position }

if (songFromUrl && library.has(songFromUrl) && songFromUrl !== resume?.songId) {
  playTrack(songFromUrl, titleFor(songFromUrl), { fromHistory: true });
} else if (resume && !isPaused) {
  playTrack(resume.songId, resume.title, {
    fromHistory: true,
    startAt: Number(resume.position),
    startPaused: true,
  });
}
