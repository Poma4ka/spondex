"use strict";

const $ = (id) => document.getElementById(id);
const PLATFORMS = ["spotify", "yandex"];
const PLATFORM_NAMES = { spotify: "Spotify", yandex: "Яндекс Музыка" };
const LIKED_ID = "liked";

const state = {
  status: null,
  playlists: [],
  current: null,
  wasSyncing: false,
  lastSync: null,
  openingId: null,
};

// ---------- helpers ----------

async function api(method, path, body) {
  const opts = { method, headers: {} };
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const resp = await fetch(path, opts);
  if (!resp.ok) {
    let msg = resp.statusText;
    try { msg = (await resp.json()).error || msg; } catch (_) { /* non-json body */ }
    throw new Error(msg);
  }
  return resp.status === 204 || resp.status === 202 ? null : resp.json();
}

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  Object.assign(node, props);
  for (const c of children) if (c !== null && c !== undefined) node.append(c);
  return node;
}

function icon(name) {
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  const use = document.createElementNS("http://www.w3.org/2000/svg", "use");
  use.setAttribute("href", "#i-" + name);
  svg.append(use);
  return svg;
}

function setIcon(button, name) {
  button.querySelector("use").setAttribute("href", "#i-" + name);
}

let toastTimer;
function toast(text, isError = false) {
  const t = $("toast");
  t.textContent = text;
  t.className = "toast" + (isError ? " error" : "");
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, isError ? 6000 : 2500);
}

async function guarded(fn) {
  try {
    await fn();
  } catch (e) {
    toast(e.message, true);
  }
}

// busy disables the button while fn runs.
async function busy(button, fn) {
  button.disabled = true;
  try {
    await guarded(fn);
  } finally {
    button.disabled = false;
  }
}

function formatDuration(ms) {
  if (!ms) return "";
  const s = Math.round(ms / 1000);
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

function relativeTime(iso) {
  const d = new Date(iso);
  if (d.getFullYear() < 2000) return "ещё не синхронизировано";
  const min = Math.floor((Date.now() - d) / 60000);
  if (min < 1) return "синхронизировано только что";
  if (min < 60) return `синхронизировано ${min} мин назад`;
  if (min < 24 * 60) return `синхронизировано ${Math.floor(min / 60)} ч назад`;
  return "синхронизировано " + d.toLocaleDateString();
}

function trackCount(n) {
  const mod10 = n % 10, mod100 = n % 100;
  const word = mod10 === 1 && mod100 !== 11 ? "трек"
    : mod10 >= 2 && mod10 <= 4 && (mod100 < 12 || mod100 > 14) ? "трека" : "треков";
  return `${n} ${word}`;
}

function marker(platform, present, title, small = false) {
  return el("span", {
    className: `pf ${present ? platform : "off"}${small ? " small" : ""}`,
    textContent: platform === "spotify" ? "S" : "Я",
    title: title || `${PLATFORM_NAMES[platform]}: ${present ? "есть" : "нет"}`,
  });
}

function trackMarkers(t, missingTitle) {
  const box = el("span", { className: "pfs" });
  for (const p of PLATFORMS) {
    const id = p === "spotify" ? t.spotifyId : t.yandexId;
    let title;
    if (!id) title = (t.notFound || []).includes(p) ? `${PLATFORM_NAMES[p]}: не найден` : missingTitle;
    box.append(marker(p, !!id, title));
  }
  return box;
}

// ---------- status & connections ----------

async function loadStatus() {
  const st = await api("GET", "/api/status");
  state.status = st;
  const ready = st.spotify.authorized && st.yandex.authorized;

  $("onboarding").hidden = ready;
  $("workspace").hidden = !ready;
  $("connections-alert").hidden = ready;

  $("sync-info").textContent = st.syncing ? "синхронизация…" : ready ? relativeTime(st.lastSync) : "";
  $("sync-now").disabled = st.syncing || !ready;
  $("sync-now").classList.toggle("spinning", st.syncing);

  // A dismissed error stays hidden until a different one appears; once errors stop, it is forgotten.
  if (!st.lastError) localStorage.removeItem("dismissedError");
  $("sync-error").hidden = !st.lastError || st.lastError === localStorage.getItem("dismissedError");
  $("sync-error-text").textContent = st.lastError ? "Ошибка синхронизации: " + st.lastError : "";

  const limitedUntil = st.spotifyLimitedUntil && new Date(st.spotifyLimitedUntil);
  $("rate-limit").hidden = !limitedUntil;
  if (limitedUntil) {
    $("rate-limit").textContent = `Spotify временно ограничил запросы до ${formatTime(limitedUntil)}. ` +
      "Поиск треков в Spotify продолжится автоматически, остальное синхронизируется как обычно.";
  }

  renderConnections(st);

  // A short sync may start and finish between polls, so lastSync changes are tracked too.
  const finished = !st.syncing && (state.wasSyncing || (state.lastSync && state.lastSync !== st.lastSync));
  state.wasSyncing = st.syncing;
  state.lastSync = st.lastSync;
  if (finished) await refresh();
}

function spotifyStateText(sp) {
  if (sp.authorized) return "Подключено";
  return sp.configured ? "Ключи сохранены, нужен вход" : "Не подключено";
}

function yandexStateText(ya) {
  if (!ya.authorized) return "Не подключено";
  if (!ya.expiry) return "Подключено (ручной токен)";
  const date = new Date(ya.expiry).toLocaleDateString();
  return ya.autoRefresh ? `Подключено · обновляется автоматически` : `Подключено до ${date}`;
}

function renderConnections(st) {
  for (const [p, text] of [["spotify", spotifyStateText(st.spotify)], ["yandex", yandexStateText(st.yandex)]]) {
    const ok = st[p].authorized;
    $(`${p}-state`).textContent = text;
    $(`${p}-state`).classList.toggle("ok", ok);
    $(`${p}-logout`).hidden = !ok;
    $(`welcome-${p}`).textContent = ok ? "подключено" : "не подключено";
    $(`welcome-${p}`).classList.toggle("ok", ok);
  }
  $("yandex-device-start").textContent = st.yandex.authorized ? "Войти заново по коду" : "Войти по коду";
}

function openConnections() {
  const sp = state.status.spotify;
  $("spotify-redirect").textContent = sp.redirectUri;
  $("spotify-client-id").value = sp.clientId || "";
  $("spotify-client-secret").value = "";
  $("spotify-client-secret").required = !sp.configured;
  $("spotify-client-secret").placeholder = sp.configured ? "Client Secret (оставьте пустым, чтобы не менять)" : "Client Secret";
  $("spotify-details").open = !sp.authorized;

  $("yandex-token-link").href = state.status.yandex.tokenUrl;
  $("yandex-token").value = "";
  $("yandex-device-code").hidden = true;
  $("yandex-device-start").hidden = false;

  $("connections").showModal();
}

let devicePoll = null;
let deviceGen = 0;

function stopDevicePolling() {
  clearTimeout(devicePoll);
  devicePoll = null;
  deviceGen++;
}

async function startDeviceAuth() {
  stopDevicePolling();
  const code = await api("POST", "/api/auth/yandex/device");
  $("yandex-device-start").hidden = true;
  $("yandex-device-code").hidden = false;
  $("yandex-device-link").href = code.verificationUrl;
  $("yandex-device-link").textContent = code.verificationUrl.replace(/^https?:\/\//, "");
  $("yandex-user-code").textContent = code.userCode;
  $("yandex-device-status").textContent = "Ожидаем подтверждения…";

  const gen = deviceGen;
  const deadline = Date.now() + code.expiresIn * 1000;
  const fail = (text) => {
    $("yandex-device-status").textContent = text;
    $("yandex-device-start").hidden = false;
  };
  const poll = async () => {
    if (!$("connections").open || gen !== deviceGen) return;
    if (Date.now() > deadline) return fail("Код истёк, получите новый.");
    try {
      const { done } = await api("POST", "/api/auth/yandex/device/poll");
      if (gen !== deviceGen) return;
      if (done) {
        $("yandex-device-code").hidden = true;
        $("yandex-device-start").hidden = false;
        toast("Яндекс Музыка подключена");
        await loadStatus();
        return;
      }
    } catch (e) {
      return fail(e.message);
    }
    devicePoll = setTimeout(poll, code.interval * 1000);
  };
  devicePoll = setTimeout(poll, code.interval * 1000);
}

// ---------- playlists ----------

async function loadPlaylists() {
  state.playlists = await api("GET", "/api/playlists");
  renderPlaylists();
}

function isLiked(pl) {
  return pl.spotifyId === LIKED_ID || pl.yandexId === LIKED_ID;
}

function renderPlaylists() {
  const ul = $("playlists");
  ul.replaceChildren();
  if (state.playlists.length === 0) {
    ul.append(el("li", { className: "muted", textContent: "Плейлистов пока нет" }));
    return;
  }
  for (const pl of state.playlists) {
    const liked = isLiked(pl);
    const li = el("li", { className: state.current && state.current.id === pl.id ? "active" : "" },
      el("span", { className: "cover" + (liked ? " liked" : "") }, icon(liked ? "heart" : "list")),
      el("div", { className: "info" },
        el("div", { className: "name", textContent: pl.name, title: pl.name }),
        el("div", { className: "sub" },
          marker("spotify", !!pl.spotifyId, null, true),
          marker("yandex", !!pl.yandexId, null, true),
          el("span", { textContent: trackCount(pl.trackCount) }),
        ),
      ),
    );
    li.onclick = () => guarded(() => openPlaylist(pl.id));
    ul.append(li);
  }
}

async function openPlaylist(id) {
  const switched = !state.current || state.current.id !== id;
  state.openingId = id;
  const pl = await api("GET", `/api/playlists/${encodeURIComponent(id)}`);
  if (state.openingId !== id) return; // a newer click won
  state.current = pl;
  $("playlist-empty").hidden = true;
  $("playlist-content").hidden = false;
  if (switched) {
    $("search-query").value = "";
    $("search-results").hidden = true;
  }
  renderPlaylist();
  renderPlaylists();
}

function renderPlaylist() {
  const pl = state.current;
  const tracks = pl.tracks || [];
  $("playlist-title").textContent = pl.name;
  $("playlist-markers").replaceChildren(marker("spotify", !!pl.spotifyId), marker("yandex", !!pl.yandexId));
  $("track-count").textContent = trackCount(tracks.length);
  $("delete-playlist").hidden = isLiked(pl);

  const filter = $("search-query").value.trim().toLowerCase();
  const visible = tracks.filter((t) =>
    !filter || (t.title + " " + t.artists.join(" ")).toLowerCase().includes(filter));

  const ul = $("tracks");
  ul.replaceChildren();
  if (visible.length === 0) {
    const text = tracks.length === 0 ? "В плейлисте пока нет треков — найдите их через поиск выше"
      : "Ничего не найдено в плейлисте. Нажмите Enter, чтобы поискать на платформах";
    ul.append(el("li", { className: "note", textContent: text }));
    return;
  }
  for (const t of visible) {
    const remove = el("button", { className: "icon-btn small action remove", title: "Удалить с обеих платформ" }, icon("x"));
    remove.onclick = () => busy(remove, () => removeTrack(t));
    ul.append(trackRow(t, trackMarkers(t, "Нет на платформе"), remove));
  }
}

function trackRow(t, markers, action) {
  return el("li", { className: "track" },
    el("div", {},
      el("div", { className: "title", textContent: t.title, title: t.title }),
      el("div", { className: "artist", textContent: t.artists.join(", ") }),
    ),
    markers,
    el("span", { className: "dur", textContent: formatDuration(t.durationMs) }),
    action,
  );
}

async function refresh() {
  await loadPlaylists();
  if (state.current && state.playlists.some((p) => p.id === state.current.id)) {
    await openPlaylist(state.current.id);
  }
}

// After a confirmed removal, further removals within this window skip the dialog; each removal extends it.
const REMOVE_CONFIRM_WINDOW_MS = 2 * 60 * 1000;
let removeConfirmedAt = 0;

async function deletePlaylist() {
  const pl = state.current;
  const where = PLATFORMS.filter((p) => (p === "spotify" ? pl.spotifyId : pl.yandexId)).map((p) => PLATFORM_NAMES[p]);
  if (!confirm(`Удалить плейлист «${pl.name}» в ${where.join(" и ")}?\n\nЭто нельзя отменить.`)) return;
  await api("DELETE", `/api/playlists/${encodeURIComponent(pl.id)}`);
  toast("Плейлист удалён");
  state.current = null;
  $("playlist-content").hidden = true;
  $("playlist-empty").hidden = false;
  await loadPlaylists();
}

async function removeTrack(t) {
  if (Date.now() - removeConfirmedAt > REMOVE_CONFIRM_WINDOW_MS &&
      !confirm(`Удалить «${t.title}» из плейлиста на обеих платформах?\n\nСледующие 2 минуты удаление будет без подтверждения.`)) return;
  removeConfirmedAt = Date.now();
  await api("DELETE", `/api/playlists/${encodeURIComponent(state.current.id)}/tracks/${encodeURIComponent(t.id)}`);
  toast("Трек удалён");
  await refresh();
}

// ---------- search ----------

function clearSearch() {
  $("search-query").value = "";
  $("search-results").hidden = true;
  renderPlaylist();
  $("search-query").focus();
}

// Yandex ids are "trackId:albumId"; the album part may differ for the same track.
const yandexKey = (id) => (id || "").split(":")[0];

function inPlaylist(t) {
  return (state.current.tracks || []).some((x) =>
    (t.spotifyId && x.spotifyId === t.spotifyId) || (t.yandexId && yandexKey(x.yandexId) === yandexKey(t.yandexId)));
}

function formatTime(d) {
  const sameDay = d.toDateString() === new Date().toDateString();
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  return sameDay ? time : `${d.toLocaleDateString()} ${time}`;
}

function searchWarningText(w) {
  const name = PLATFORM_NAMES[w.platform];
  return w.limitedUntil
    ? `${name}: лимит запросов до ${formatTime(new Date(w.limitedUntil))}, показаны результаты остальных платформ.`
    : `${name}: поиск не удался (${w.error}).`;
}

async function search(query) {
  const list = $("search-list");
  list.replaceChildren(el("li", { className: "note", textContent: "Ищем…" }));
  $("search-results").hidden = false;

  $("search-warnings").hidden = true;

  let results;
  try {
    const res = await api("GET", "/api/search?q=" + encodeURIComponent(query));
    results = res.tracks;
    const warnings = res.warnings || [];
    $("search-warnings").hidden = warnings.length === 0;
    $("search-warnings").textContent = warnings.map(searchWarningText).join(" ");
  } catch (e) {
    list.replaceChildren(el("li", { className: "note", textContent: "Поиск не удался: " + e.message }));
    return;
  }
  list.replaceChildren();
  if (results.length === 0) {
    list.append(el("li", { className: "note", textContent: "Ничего не найдено" }));
    return;
  }
  for (const t of results) {
    const added = inPlaylist(t);
    const add = el("button", {
      className: "icon-btn small action visible " + (added ? "done" : "add"),
      title: added ? "Уже в плейлисте" : "Добавить на обе платформы",
      disabled: added,
    }, icon(added ? "check" : "plus"));
    add.onclick = () => busy(add, async () => {
      const res = await api("POST", `/api/playlists/${encodeURIComponent(state.current.id)}/tracks`, t);
      const notFound = res.notFound || [];
      const missing = notFound.map((p) => PLATFORM_NAMES[p]);
      // No id and no not-found marker: the lookup was postponed by a rate limit.
      const later = PLATFORMS.filter((p) => !(p === "spotify" ? res.spotifyId : res.yandexId) && !notFound.includes(p))
        .map((p) => PLATFORM_NAMES[p]);
      toast(missing.length ? `Добавлен, но не найден в: ${missing.join(", ")}`
        : later.length ? `Добавлен; в ${later.join(", ")} появится после снятия лимита запросов` : "Трек добавлен");
      add.className = "icon-btn small action visible done";
      setIcon(add, "check");
      await refresh();
    }).then(() => { add.disabled = add.classList.contains("done"); });
    list.append(trackRow(t, trackMarkers(t, "Не найден в результатах — будет найден при добавлении"), add));
  }
}

// ---------- theme ----------

const THEMES = ["system", "light", "dark"];
const THEME_META = {
  system: { icon: "system", title: "Тема: системная" },
  light: { icon: "sun", title: "Тема: светлая" },
  dark: { icon: "moon", title: "Тема: тёмная" },
};

function applyTheme() {
  const pref = localStorage.getItem("theme") || "system";
  const dark = pref === "dark" || (pref === "system" && matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
  setIcon($("theme-toggle"), THEME_META[pref].icon);
  $("theme-toggle").title = THEME_META[pref].title;
}

// ---------- wiring ----------

function bind() {
  $("theme-toggle").onclick = () => {
    const cur = localStorage.getItem("theme") || "system";
    localStorage.setItem("theme", THEMES[(THEMES.indexOf(cur) + 1) % THEMES.length]);
    applyTheme();
  };
  matchMedia("(prefers-color-scheme: dark)").addEventListener("change", applyTheme);

  $("sync-now").onclick = () => guarded(async () => {
    await api("POST", "/api/sync");
    $("sync-now").classList.add("spinning");
    setTimeout(() => guarded(loadStatus), 700);
  });

  $("open-connections").onclick = openConnections;
  $("welcome-connect").onclick = openConnections;
  for (const btn of document.querySelectorAll("[data-close]")) {
    btn.onclick = () => btn.closest("dialog").close();
  }
  $("connections").addEventListener("close", stopDevicePolling);

  $("spotify-redirect").onclick = () => guarded(async () => {
    const node = $("spotify-redirect");
    if (!navigator.clipboard) {
      getSelection().selectAllChildren(node);
      toast("Адрес выделен — нажмите Ctrl+C");
      return;
    }
    await navigator.clipboard.writeText(node.textContent);
    toast("Redirect URI скопирован");
  });
  $("spotify-form").onsubmit = (e) => {
    e.preventDefault();
    busy(e.submitter, async () => {
      const { authUrl } = await api("POST", "/api/auth/spotify", {
        clientId: $("spotify-client-id").value.trim(),
        clientSecret: $("spotify-client-secret").value.trim(),
      });
      location.href = authUrl;
    });
  };
  $("spotify-logout").onclick = () => guarded(async () => {
    await api("DELETE", "/api/auth/spotify");
    await loadStatus();
  });

  $("yandex-device-start").onclick = () => busy($("yandex-device-start"), startDeviceAuth);
  $("yandex-form").onsubmit = (e) => {
    e.preventDefault();
    busy(e.submitter, async () => {
      await api("POST", "/api/auth/yandex", { token: $("yandex-token").value.trim() });
      $("yandex-token").value = "";
      toast("Яндекс Музыка подключена");
      await loadStatus();
    });
  };
  $("yandex-logout").onclick = () => guarded(async () => {
    await api("DELETE", "/api/auth/yandex");
    await loadStatus();
  });

  $("new-playlist").onclick = () => {
    $("create-playlist").hidden = false;
    $("playlist-name").focus();
  };
  $("playlist-name").onblur = () => { if (!$("playlist-name").value) $("create-playlist").hidden = true; };
  $("playlist-name").onkeydown = (e) => {
    if (e.key === "Escape") {
      $("playlist-name").value = "";
      $("create-playlist").hidden = true;
    }
  };
  $("create-playlist").onsubmit = (e) => {
    e.preventDefault();
    guarded(async () => {
      const pl = await api("POST", "/api/playlists", { name: $("playlist-name").value });
      $("playlist-name").value = "";
      $("create-playlist").hidden = true;
      toast("Плейлист создан");
      await loadPlaylists();
      await openPlaylist(pl.id);
    });
  };

  $("search-query").oninput = () => state.current && renderPlaylist();
  $("search-query").onkeydown = (e) => {
    if (e.key === "Escape") clearSearch();
  };
  $("search-form").onsubmit = (e) => {
    e.preventDefault();
    const q = $("search-query").value.trim();
    if (q) guarded(() => search(q));
  };
  $("search-close").onclick = clearSearch;
  $("delete-playlist").onclick = () => busy($("delete-playlist"), deletePlaylist);
  $("sync-error-close").onclick = () => {
    localStorage.setItem("dismissedError", state.status.lastError);
    $("sync-error").hidden = true;
  };

  document.addEventListener("keydown", (e) => {
    const typing = ["INPUT", "TEXTAREA"].includes(document.activeElement.tagName);
    if (e.key === "/" && !typing && !$("playlist-content").hidden) {
      e.preventDefault();
      $("search-query").focus();
    }
  });
}

function showRedirectError() {
  const err = new URLSearchParams(location.search).get("error");
  if (!err) return;
  toast(err, true);
  history.replaceState(null, "", location.pathname);
}

bind();
applyTheme();
showRedirectError();
guarded(async () => {
  await loadStatus();
  await loadPlaylists();
});
setInterval(() => guarded(loadStatus), 5000);
