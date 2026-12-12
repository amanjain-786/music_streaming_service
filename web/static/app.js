/* =====================================================================
   HOW THIS FILE IS ORGANIZED
     1. DOM      every element we touch, looked up once
     2. STATE    the few variables that change over time
     3. HELPERS  small pure functions
     4. LIBRARY  tiles, song rows, search/filter, list/grid view
     5. PLAYER   play a track, progress saving, play counts
     6. QUEUE    add / play next / render the queue panel
     7. DRAWERS  hamburger menu + queue drawer on small screens
     8. EVENTS   all addEventListener calls in one place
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
  mostPlayed: $("mostPlayed"),
  search: $("search"),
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
  saveQueueForm: $("saveQueueForm"),
  saveQueueName: $("saveQueueName"),
  cancelSaveQueue: $("cancelSaveQueue"),
  saveQueueNote: $("saveQueueNote"),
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
};

/* ---------------------------------------------------------------------
   2. STATE
   --------------------------------------------------------------------- */
const MIN_VIDEO_WIDTH = 320;
const MAX_VIDEO_WIDTH = 1200;
const DEFAULT_VIDEO_WIDTH = 760;
const AUDIO_PLAYER_WIDTH = 880;

const DATA_SAVER_KEY = "dataSaver"; // localStorage key, see initialDataSaver()

const state = {
  currentId: "", // song ID of the loaded song, as a string ("" = nothing yet)
  activeMedia: dom.audio, // whichever of <audio>/<video> is in use
  hls: null, // the hls.js player while an encrypted song is loaded
  dataSaver: initialDataSaver(), // hold songs at the lowest level (64k)
  bytesStreamed: 0, // HLS chunk bytes downloaded since the page opened
  scrubbing: false, // true while dragging the seek bar
  countArmed: false, // true until the play count for this song is sent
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
  dom.allSongs.querySelectorAll(".track").forEach((row) => {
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

// Adds the thumbnail + round play button to a "Most played" tile.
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
    const text = (
      row.dataset.title +
      " " +
      (row.dataset.folder || "")
    ).toLowerCase();
    const matchesText = term === "" || text.includes(term);
    const matchesType =
      type === "all" || type === row.dataset.kind;
    row.hidden = !matchesText || !matchesType;
  });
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
  if ("mediaSession" in navigator) {
    navigator.mediaSession.playbackState = activeMedia.paused
      ? "paused"
      : "playing";
  }
}

// After a play is recorded: +1 on the row, and add/sort the "Most played" tile.
function bumpCount(id, title) {
  const increment = (el) => {
    const count = el?.querySelector(".play-count");
    if (count) count.textContent = String(Number(count.textContent) + 1);
  };

  const row = findById(id, ".track");
  increment(row);

  dom.mostPlayed.querySelector(".empty")?.remove();

  let tile = findById(id, ".tile");
  if (!tile) {
    tile = createTile(id, title, row?.dataset.kind);
    decorateTile(tile);
    dom.mostPlayed.prepend(tile);
  }
  increment(tile);

  // keep the strip sorted by play count, highest first
  const countOf = (t) => Number(t.querySelector(".play-count").textContent);
  [...dom.mostPlayed.querySelectorAll(".tile")]
    .sort((a, b) => countOf(b) - countOf(a))
    .forEach((t) => dom.mostPlayed.appendChild(t));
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
  meta.className = "meta";
  meta.innerHTML = '<span class="play-count">0</span> plays by you';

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
  const { fromHistory = false, startAt = 0, startPaused = false } = options;
  if (!id) return;
  if (isPaused) {
    nudgePausedBanner(); // a paused account can browse but not play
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

  stopCurrentMedia();
  state.activeMedia = media;
  state.currentId = id;
  state.countArmed = true;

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
  media
    .play()
    .then(() => recordPlay(media, id))
    .catch((err) => {
      console.error("Playback error:", err);
      syncActive();
    });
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

// Previous / next song in the visible library order (-1 or +1).
function playAdjacentTrack(direction) {
  const tracks = [...dom.allSongs.querySelectorAll(".track")];
  const currentIndex = tracks.findIndex((t) => t.dataset.songId === state.currentId);
  if (currentIndex < 0) return;

  for (let i = currentIndex + direction; i >= 0 && i < tracks.length; i += direction) {
    if (!tracks[i].hidden) {
      playTrack(tracks[i].dataset.songId, tracks[i].dataset.title);
      return;
    }
  }
}

// Update the seek bar and the two time labels.
function paintTime() {
  const media = state.activeMedia;
  if (!Number.isFinite(media.duration)) return;
  dom.scrub.max = String(media.duration);
  if (!state.scrubbing) dom.scrub.value = String(media.currentTime);
  dom.curTime.textContent = formatTime(media.currentTime);
  dom.durTime.textContent = formatTime(media.duration);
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

  // playTrack would pause if it's the same song, so restart it instead.
  // Re-arm the counter so this replay counts as a play too.
  if (next.id === state.currentId) {
    state.countArmed = true;
    state.activeMedia.currentTime = 0;
    state.activeMedia.play().catch(() => {});
    return true;
  }
  playTrack(next.id, next.title);
  return true;
}

// "Next" = queued song if there is one, otherwise next in the library.
function playNextTrack() {
  if (playFromQueue()) return;
  playAdjacentTrack(1);
}

function handleMediaEnded() {
  syncActive();
  playNextTrack();
}

// Draw the queue panel (and the badge on the floating button).
function renderQueue() {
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
  dom.saveQueueNote.hidden = true;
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
    showQueueNote(`Saved "${playlist.name}" with ${playlist.songs.length} song(s).`);
  } catch (err) {
    showQueueNote("Could not save: " + err.message, true);
  } finally {
    button.disabled = false;
  }
}

function showQueueNote(text, isError = false) {
  const note = dom.saveQueueNote;
  note.textContent = text;
  note.classList.toggle("is-error", isError);
  note.hidden = false;
  window.clearTimeout(note.hideTimer);
  note.hideTimer = window.setTimeout(() => (note.hidden = true), 4000);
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

// Draw the playlist list inside the menu drawer.
function renderPlaylists() {
  dom.playlistList.textContent = "";
  if (state.playlists.length === 0) {
    dom.playlistList.appendChild(
      emptyItem("pl-empty", "No playlists yet. Create one above."),
    );
    return;
  }

  state.playlists.forEach((playlist) => {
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
      makeButton("pl-action", "✕", "Delete " + playlist.name, { action: "delete", id }),
    );

    const li = document.createElement("li");
    li.className = "pl-item";
    li.appendChild(head);

    if (open) {
      const songs = document.createElement("ol");
      songs.className = "pl-songs";
      if (playlist.songs.length === 0) {
        songs.appendChild(emptyItem("pl-empty", "Empty. Use ♪+ on a song to add it."));
      }
      playlist.songs.forEach((song, index) => {
        const row = document.createElement("li");
        row.className = "pl-song";
        row.append(
          makeButton("pl-song-title", song.title, "Play " + song.title, { action: "playsong", id, index }),
          makeButton("pl-action", "✕", "Remove " + song.title + " from playlist", { action: "removesong", id, songId: song.id }),
        );
        songs.appendChild(row);
      });
      li.appendChild(songs);
    }
    dom.playlistList.appendChild(li);
  });
}

async function handlePlaylistListClick(event) {
  const btn = event.target.closest("button[data-action]");
  if (!btn) return;
  const playlist = state.playlists.find((p) => p.id === Number(btn.dataset.id));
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
        if (confirm('Delete playlist "' + playlist.name + '"?')) {
          await deletePlaylist(playlist.id);
        }
        break;
    }
  } catch (err) {
    console.error("Playlist action failed:", err);
    alert("Something went wrong. Please try again.");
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
  } catch (err) {
    console.error("Could not add song to playlist:", err);
    alert("Could not add the song to that playlist.");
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
    const name = dom.newPlaylistName.value.trim();
    if (!name) return;
    try {
      await createPlaylist(name);
      dom.newPlaylistName.value = "";
    } catch (err) {
      console.error("Could not create playlist:", err);
      alert("Could not create the playlist.");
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
      alert("Could not create the playlist.");
    }
  });
  dom.closePicker.addEventListener("click", () => dom.playlistPicker.close());
  dom.playlistPicker.addEventListener("click", (event) => {
    if (event.target === dom.playlistPicker) dom.playlistPicker.close(); // click on the dim area
  });

  loadPlaylists();
}

/* ---------------------------------------------------------------------
   8. EVENTS
   --------------------------------------------------------------------- */

// ---- Clicks anywhere on the page: "+" buttons and play-on-click ----
document.body.addEventListener("click", (event) => {
  const playlistBtn = event.target.closest(".playlist-btn");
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
    setDrawer(null);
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
dom.playPause.addEventListener("click", () => {
  const media = state.activeMedia;
  if (!media.src) return;
  if (media.paused) media.play().then(syncActive).catch(() => {});
  else media.pause();
  syncActive();
});
dom.previousTrack.addEventListener("click", () => playAdjacentTrack(-1));
dom.nextTrack.addEventListener("click", playNextTrack);
dom.locateCurrent.addEventListener("click", () => scrollToSong(state.currentId));

dom.volume.addEventListener("input", () => {
  dom.audio.volume = Number(dom.volume.value);
  dom.video.volume = Number(dom.volume.value);
});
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
    recordPlay(media);
  });
  media.addEventListener("timeupdate", paintTime);
  media.addEventListener("loadedmetadata", paintTime);
  media.addEventListener("play", syncActive);
  media.addEventListener("pause", () => {
    syncActive();
    if (state.activeMedia === media) savePlaybackProgress();
  });
  media.addEventListener("ended", handleMediaEnded);
  media.addEventListener("error", () => handleMediaError(media));
});

// ---- Headphone / lock-screen controls ----
if ("mediaSession" in navigator) {
  const session = navigator.mediaSession;
  session.setActionHandler("nexttrack", playNextTrack);
  session.setActionHandler("previoustrack", () => playAdjacentTrack(-1));
  session.setActionHandler("play", () => {
    if (state.activeMedia.src) state.activeMedia.play().catch(console.error);
  });
  session.setActionHandler("pause", () => state.activeMedia.pause());
}

// ---- Library controls ----
dom.search.addEventListener("input", filterLibrary);
dom.mediaFilter.addEventListener("change", filterLibrary);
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
dom.saveQueue.addEventListener("click", openSaveQueueForm);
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
   8b. SESSION
       Login gives the browser two HttpOnly cookies this script can't read:
       a 15-minute access token sent with every request, and a 30-day
       refresh token that buys a new access token at /api/auth/refresh.
       This section keeps the access token fresh and reacts when the server
       says the account changed.
   --------------------------------------------------------------------- */
const accountStatus = document.body.dataset.accountStatus; // "active" | "paused"
const isPaused = accountStatus === "paused";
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
  if (!response.ok || id !== state.currentId || media.dataset.retried === id) {
    syncActive();
    return;
  }
  media.dataset.retried = id;
  destroyHls();
  loadSource(media, id, resumeAt, !wasPlaying);
  if (wasPlaying) media.play().catch(() => syncActive());
  else syncActive();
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
setVideoWidth(state.videoWidth, false);
decorateAllTiles();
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
