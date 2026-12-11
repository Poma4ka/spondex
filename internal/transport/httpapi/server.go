package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"spondex/internal/domain"
	"spondex/internal/service"
)

type BasicAuth struct {
	User     string
	Password string
}

type Server struct {
	svc *service.Service
}

func NewHandler(svc *service.Service, static fs.FS, auth BasicAuth) http.Handler {
	s := &Server{svc: svc}
	mux := http.NewServeMux()

	mux.Handle("GET /", http.FileServerFS(static))

	mux.HandleFunc("GET /auth/spotify/callback", s.spotifyCallback)

	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("POST /api/auth/spotify", s.spotifySettings)
	mux.HandleFunc("POST /api/auth/yandex", s.yandexLogin)
	mux.HandleFunc("POST /api/auth/yandex/device", s.yandexDeviceStart)
	mux.HandleFunc("POST /api/auth/yandex/device/poll", s.yandexDevicePoll)
	mux.HandleFunc("DELETE /api/auth/{platform}", s.logout)
	mux.HandleFunc("POST /api/sync", s.sync)

	mux.HandleFunc("GET /api/playlists", s.playlists)
	mux.HandleFunc("POST /api/playlists", s.createPlaylist)
	mux.HandleFunc("GET /api/playlists/{id}", s.playlist)
	mux.HandleFunc("DELETE /api/playlists/{id}", s.deletePlaylist)
	mux.HandleFunc("POST /api/playlists/{id}/tracks", s.addTrack)
	mux.HandleFunc("DELETE /api/playlists/{id}/tracks/{trackId}", s.removeTrack)
	mux.HandleFunc("GET /api/search", s.search)

	if auth.User == "" {
		return mux
	}
	return basicAuth(mux, auth)
}

func basicAuth(next http.Handler, auth BasicAuth) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok ||
			subtle.ConstantTimeCompare([]byte(user), []byte(auth.User)) != 1 ||
			subtle.ConstantTimeCompare([]byte(pass), []byte(auth.Password)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="spondex"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) spotifySettings(w http.ResponseWriter, r *http.Request) {
	var app domain.SpotifyApp
	if !decode(w, r, &app) {
		return
	}
	authURL, err := s.svc.SetSpotifyApp(r.Context(), app)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"authUrl": authURL})
}

// spotifyCallback finishes the browser OAuth flow; errors are passed to the UI via the query string.
func (s *Server) spotifyCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		redirectWithError(w, r, "spotify authorization failed: "+e)
		return
	}
	if err := s.svc.SpotifyCallback(r.Context(), q.Get("state"), q.Get("code")); err != nil {
		log.Error().Err(err).Msg("spotify callback")
		redirectWithError(w, r, err.Error())
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func redirectWithError(w http.ResponseWriter, r *http.Request, msg string) {
	http.Redirect(w, r, "/?error="+url.QueryEscape(msg), http.StatusFound)
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.Status())
}

func (s *Server) yandexLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.Token == "" {
		writeJSON(w, http.StatusBadRequest, errorBody("token is required"))
		return
	}
	if err := s.svc.SetYandexToken(r.Context(), req.Token); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) yandexDeviceStart(w http.ResponseWriter, r *http.Request) {
	code, err := s.svc.StartYandexDeviceAuth(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, code)
}

func (s *Server) yandexDevicePoll(w http.ResponseWriter, r *http.Request) {
	done, err := s.svc.PollYandexDeviceAuth(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"done": done})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	p := domain.Platform(r.PathValue("platform"))
	if p != domain.Spotify && p != domain.Yandex {
		writeJSON(w, http.StatusNotFound, errorBody("unknown platform"))
		return
	}
	if err := s.svc.Logout(r.Context(), p); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) sync(w http.ResponseWriter, _ *http.Request) {
	s.svc.TriggerSync()
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) playlists(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.Playlists())
}

func (s *Server) playlist(w http.ResponseWriter, r *http.Request) {
	pl, err := s.svc.Playlist(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pl)
}

func (s *Server) createPlaylist(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &req) {
		return
	}
	pl, err := s.svc.CreatePlaylist(r.Context(), req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, pl)
}

func (s *Server) addTrack(w http.ResponseWriter, r *http.Request) {
	var t domain.Track
	if !decode(w, r, &t) {
		return
	}
	if t.SpotifyID == "" && t.YandexID == "" {
		writeJSON(w, http.StatusBadRequest, errorBody("spotifyId or yandexId is required"))
		return
	}
	added, err := s.svc.AddTrack(r.Context(), r.PathValue("id"), t)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, added)
}

func (s *Server) removeTrack(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.RemoveTrack(r.Context(), r.PathValue("id"), r.PathValue("trackId")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	result, err := s.svc.Search(r.Context(), r.URL.Query().Get("q"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeletePlaylist(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// decode accepts only JSON bodies: cross-site forms cannot send this content type without a CORS
// preflight, which the server never allows.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		writeJSON(w, http.StatusUnsupportedMediaType, errorBody("content type must be application/json"))
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid json: "+err.Error()))
		return false
	}
	return true
}

func errorBody(msg string) map[string]string { return map[string]string{"error": msg} }

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	var limited *domain.RateLimitError
	switch {
	case errors.As(err, &limited):
		status = http.StatusTooManyRequests
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(time.Until(limited.Until).Seconds())+1)))
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, service.ErrInvalid):
		status = http.StatusBadRequest
	case errors.Is(err, service.ErrBusy):
		status = http.StatusConflict
	case errors.Is(err, domain.ErrUnauthorized), errors.Is(err, service.ErrNotReady):
		status = http.StatusPreconditionFailed
	default:
		log.Error().Err(err).Msg("request failed")
	}
	writeJSON(w, status, errorBody(err.Error()))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
