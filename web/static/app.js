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

const state = {
  currentFile: "", // relative path of the loaded song ("" = nothing yet)
  activeMedia: dom.audio, // whichever of <audio>/<video> is in use
  scrubbing: false, // true while dragging the seek bar
  countArmed: false, // true until the play count for this song is sent
  videoWidth: loadSavedVideoWidth(),
  queue: [], // upcoming songs: [{ file, title }, ...]
  openDrawer: null, // "menu" | "queue" | null
  playlists: [], // [{ id, name, songs: [{ id, file, title }] }] from /playlists
  expandedPlaylists: new Set(), // playlist ids that are open in the drawer
  pickerFile: "", // song the "add to playlist" dialog is about
  pickerButton: null, // the ♪+ button that opened it (for the ✓ flash)
};

function loadSavedVideoWidth() {
  const saved = Number(localStorage.getItem("videoPlayerWidth"));
  return Number.isFinite(saved) && saved >= MIN_VIDEO_WIDTH
    ? saved
    : DEFAULT_VIDEO_WIDTH;
}

/* ---------------------------------------------------------------------
   3. HELPERS
   --------------------------------------------------------------------- */
function isVideoFile(file) {
  return /\.(mp4|m4v|mov|webm|mkv|avi|wmv|flv|3gp)$/i.test(file || "");
}

function mediaFor(file) {
  return isVideoFile(file) ? dom.video : dom.audio;
}

// "75" -> "1:15"
function formatTime(value) {
  const total = Math.max(0, Math.floor(Number(value) || 0));
  const minutes = Math.floor(total / 60);
  const seconds = String(total % 60).padStart(2, "0");
  return minutes + ":" + seconds;
}

// Find an element that has data-file="<file>", optionally limited by a selector.
function findByFile(file, selector = "") {
  return document.querySelector(
    selector + '[data-file="' + CSS.escape(file) + '"]',
  );
}

function titleFor(file) {
  const el = findByFile(file);
  if (el && el.dataset.title) return el.dataset.title;
  const name = file.split("/").pop() || file;
  return name.replace(/\.[^.]+$/, "");
}

function firstLetter(text) {
  return Array.from((text || "?").trim())[0]?.toUpperCase() || "?";
}

/* ---------------------------------------------------------------------
   4. LIBRARY (tiles, rows, filter, view mode)
   --------------------------------------------------------------------- */

// Adds the thumbnail + round play button to a "Most played" tile.
function decorateTile(tile) {
  const file = tile.dataset.file || "";
  if (!file) return;
  const title = tile.dataset.title || "";

  tile.querySelector(".tile-thumb")?.remove();
  tile.title = title;

  const label = document.createElement("div");
  label.className = "thumb-label";
  label.textContent = isVideoFile(file) ? "VIDEO" : firstLetter(title);

  const playButton = document.createElement("button");
  playButton.className = "disc play-btn";
  playButton.type = "button";
  playButton.dataset.file = file;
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
    kind.textContent = isVideoFile(track.dataset.file) ? "Video" : "Audio";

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
      type === "all" || (type === "video") === isVideoFile(row.dataset.file);
    row.hidden = !matchesText || !matchesType;
  });
}

// Smooth-scroll the "All songs" list to a song and flash it.
function scrollToSong(file) {
  if (!file) return;
  const row = findByFile(file, ".track");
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
  const { currentFile, activeMedia } = state;
  const playing = Boolean(currentFile) && !activeMedia.paused;

  document.querySelectorAll(".tile, .track").forEach((el) => {
    const isCurrent = el.dataset.file === currentFile;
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
function bumpCount(file, title) {
  const increment = (el) => {
    const count = el?.querySelector(".play-count");
    if (count) count.textContent = String(Number(count.textContent) + 1);
  };

  const row = findByFile(file, ".track");
  increment(row);

  dom.mostPlayed.querySelector(".empty")?.remove();

  let tile = findByFile(file, ".tile");
  if (!tile) {
    tile = createTile(file, title, row?.dataset.songId);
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

function createTile(file, title, songId) {
  const tile = document.createElement("article");
  tile.className = "tile";
  tile.dataset.file = file;
  tile.dataset.title = title;
  if (songId) tile.dataset.songId = songId;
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
    fromHistory  true when the URL already has ?song= (skips pushState)
    startAt      seconds to jump to once metadata has loaded
    startPaused  load the song but don't start it (used for "resume")
*/
function playTrack(file, title, options = {}) {
  const { fromHistory = false, startAt = 0, startPaused = false } = options;
  if (!file) return;

  const media = mediaFor(file);
  const displayTitle = title || titleFor(file);

  if (state.currentFile === file && media.src) {
    if (media.paused) media.play().catch(() => {});
    else media.pause();
    syncActive();
    return;
  }

  stopCurrentMedia();
  state.activeMedia = media;
  state.currentFile = file;
  state.countArmed = true;

  loadSource(media, file, startAt, startPaused);
  showPlayer(file, displayTitle);
  updateMediaSession(displayTitle);
  if (!fromHistory) pushSongToUrl(file);
  renderQueue();

  if (startPaused) {
    media.load();
    syncActive();
    return;
  }
  media
    .play()
    .then(() => recordPlay(media, file))
    .catch((err) => {
      console.error("Playback error:", err);
      syncActive();
    });
}

function stopCurrentMedia() {
  dom.audio.pause();
  dom.video.pause();
  if (state.currentFile && state.activeMedia.src) savePlaybackProgress();
  dom.audio.src = "";
  dom.video.src = "";
}

function loadSource(media, file, startAt, startPaused) {
  if (startPaused) media.preload = "metadata";
  if (startAt > 0) {
    media.addEventListener(
      "loadedmetadata",
      () => {
        if (state.currentFile !== file || !Number.isFinite(media.duration)) return;
        media.currentTime = Math.min(startAt, Math.max(0, media.duration - 0.1));
      },
      { once: true },
    );
  }
  media.src = "/stream?file=" + encodeURIComponent(file);
}

function showPlayer(file, title) {
  dom.player.classList.remove("is-video");
  if (isVideoFile(file)) {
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

function pushSongToUrl(file) {
  const search = "?" + new URLSearchParams({ song: file }).toString();
  if (location.search !== search) history.pushState({ file }, "", "/" + search);
}

// Tell the server where we are in the song (also called every 5s while playing).
function savePlaybackProgress(keepalive = false) {
  const { currentFile, activeMedia } = state;
  if (!currentFile || !activeMedia.src || !Number.isFinite(activeMedia.currentTime)) {
    return;
  }
  const request = fetch("/progress", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({
      file: currentFile,
      position: String(activeMedia.currentTime),
    }),
    keepalive,
  });
  if (keepalive) return;
  request
    .then((response) => {
      if (!response.ok) console.error("Could not save playback position:", response.status);
    })
    .catch((err) => console.error("Could not save playback position:", err));
}

// Send "this song was played" to the server once per song load.
function recordPlay(target, expectedFile = state.currentFile) {
  if (
    !state.countArmed ||
    !expectedFile ||
    expectedFile !== state.currentFile ||
    !target.src
  ) {
    return;
  }
  const srcFile = new URL(target.src, location.origin).searchParams.get("file");
  if (srcFile !== expectedFile) return;

  state.countArmed = false;
  const file = state.currentFile;
  const title = dom.playerTitle.textContent;

  fetch("/played", {
    method: "POST",
    credentials: "same-origin",
    headers: { "Content-Type": "application/x-www-form-urlencoded" },
    body: new URLSearchParams({ file, title }),
  })
    .then(async (response) => {
      if (!response.ok) {
        const details = await response.text();
        throw new Error(`/played failed (${response.status}): ${details}`);
      }
      bumpCount(file, title);
    })
    .catch((err) => console.error("Could not record play:", err));
}

// Previous / next song in the visible library order (-1 or +1).
function playAdjacentTrack(direction) {
  const tracks = [...dom.allSongs.querySelectorAll(".track")];
  const currentIndex = tracks.findIndex((t) => t.dataset.file === state.currentFile);
  if (currentIndex < 0) return;

  for (let i = currentIndex + direction; i >= 0 && i < tracks.length; i += direction) {
    if (!tracks[i].hidden) {
      playTrack(tracks[i].dataset.file, tracks[i].dataset.title);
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

function addToQueue(file, title) {
  if (!file) return;
  if (state.queue.some((item) => item.file === file)) return; // no duplicates

  state.queue.push({ file, title: title || titleFor(file) });
  renderQueue();

  // nothing loaded yet -> start playing right away
  if (!state.currentFile) playFromQueue();
}

// Take the first queued song and play it. Returns false if the queue is empty.
function playFromQueue() {
  const next = state.queue.shift();
  renderQueue();
  if (!next) return false;

  // playTrack would pause if it's the same song, so restart it instead
  if (next.file === state.currentFile) {
    state.activeMedia.currentTime = 0;
    state.activeMedia.play().catch(() => {});
    return true;
  }
  playTrack(next.file, next.title);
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
  dom.locateCurrent.disabled = !state.currentFile;
  dom.queueCount.textContent = String(state.queue.length);
  dom.queueNowTitle.textContent = state.currentFile
    ? dom.playerTitle.textContent || titleFor(state.currentFile)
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
      renderQueue();
      break;
    case "play":
      state.queue.splice(index, 1);
      playTrack(item.file, item.title); // also re-renders the queue
      break;
    case "locate":
      setDrawer(null); // on phones, close the drawer so the list is visible
      scrollToSong(item.file);
      break;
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

// Small fetch wrapper: GET when there are no params, POST (form-encoded) otherwise.
async function api(url, params) {
  const response = await fetch(url, {
    method: params ? "POST" : "GET",
    credentials: "same-origin",
    headers: params
      ? { "Content-Type": "application/x-www-form-urlencoded" }
      : undefined,
    body: params ? new URLSearchParams(params) : undefined,
  });
  if (!response.ok) throw new Error((await response.text()) || response.status);
  return response.status === 204 ? null : response.json();
}

async function loadPlaylists() {
  try {
    state.playlists = await api("/playlists");
  } catch (err) {
    console.error("Could not load playlists:", err);
  }
  renderPlaylists();
}

async function createPlaylist(name) {
  const playlist = await api("/playlists/create", { name });
  state.playlists.push(playlist);
  renderPlaylists();
  return playlist;
}

async function deletePlaylist(id) {
  await api("/playlists/delete", { playlist_id: id });
  state.playlists = state.playlists.filter((p) => p.id !== id);
  state.expandedPlaylists.delete(id);
  renderPlaylists();
}

async function addSongToPlaylist(playlistId, file) {
  await api("/playlists/add", { playlist_id: playlistId, file });
  await loadPlaylists();
}

async function removeSongFromPlaylist(playlistId, songId) {
  await api("/playlists/remove", { playlist_id: playlistId, song_id: songId });
  await loadPlaylists();
}

// Play a list of songs: the first starts now, the rest become the queue.
function playSongs(songs) {
  if (songs.length === 0) return;
  state.queue = songs.map(({ file, title }) => ({ file, title }));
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
function openPlaylistPicker(file, sourceButton) {
  state.pickerFile = file;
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
    const already = playlist.songs.some((song) => song.file === state.pickerFile);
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
    await addSongToPlaylist(playlistId, state.pickerFile);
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
    if (source?.dataset.file) openPlaylistPicker(source.dataset.file, playlistBtn);
    return;
  }

  const queueBtn = event.target.closest(".queue-btn");
  if (queueBtn) {
    const source = queueBtn.closest(".track, .tile");
    if (source?.dataset.file) {
      addToQueue(source.dataset.file, source.dataset.title);
      flashButton(queueBtn);
    }
    return; // don't fall through to "play this song"
  }

  const source = event.target.closest(".track, .tile");
  if (source?.dataset.file) playTrack(source.dataset.file, source.dataset.title);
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
dom.locateCurrent.addEventListener("click", () => scrollToSong(state.currentFile));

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
  media.addEventListener("playing", () => recordPlay(media));
  media.addEventListener("timeupdate", paintTime);
  media.addEventListener("loadedmetadata", paintTime);
  media.addEventListener("play", syncActive);
  media.addEventListener("pause", () => {
    syncActive();
    if (state.activeMedia === media) savePlaybackProgress();
  });
  media.addEventListener("ended", handleMediaEnded);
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
  scrollToSong(state.currentFile);
});
dom.clearQueue.addEventListener("click", () => {
  state.queue.length = 0;
  renderQueue();
});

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
window.addEventListener("pagehide", () => savePlaybackProgress(true));
document.addEventListener("visibilitychange", () => {
  if (document.visibilityState === "hidden") savePlaybackProgress(true);
});
window.addEventListener("popstate", () => {
  const song = new URLSearchParams(location.search).get("song");
  if (!song) {
    dom.audio.pause();
    dom.video.pause();
    syncActive();
    return;
  }
  playTrack(song, titleFor(song), { fromHistory: true });
});

/* ---------------------------------------------------------------------
   9. START
   --------------------------------------------------------------------- */
setVideoWidth(state.videoWidth, false);
decorateAllTiles();
renderQueue();
initPlaylists();

const songFromUrl = new URLSearchParams(location.search).get("song");
if (dom.savedPlaybackState) {
  // resume where the user left off, but paused
  const { file, title, position } = dom.savedPlaybackState.dataset;
  playTrack(file, title, {
    fromHistory: true,
    startAt: Number(position),
    startPaused: true,
  });
} else if (songFromUrl) {
  playTrack(songFromUrl, titleFor(songFromUrl), { fromHistory: true });
}
