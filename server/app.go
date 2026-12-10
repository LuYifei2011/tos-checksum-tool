package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	tosapp "github.com/LuYifei2011/tos-app-kit/go"
	appconfig "tos-checksum-tool"
)

type application struct {
	config         appconfig.Config
	web            string
	dev            bool
	verify         tosapp.SessionVerifier
	files          http.Handler
	downloadClient *http.Client
	devRoot        string
	slots          chan struct{}
}

func localRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil || (host != "127.0.0.1" && host != "[::1]" && host != "::1" && host != "localhost") {
		return false
	}
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	u, err := url.Parse(origins[0])
	return err == nil && u.Scheme == "http" && u.User == nil && u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" &&
		(u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1")
}

func (a *application) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-TOS-App-Version", a.config.Version)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "same-origin")
	if a.dev && !localRequest(r) {
		writeFailure(w, &apiError{403, "ORIGIN_MISMATCH"})
		return
	}
	p := tosapp.StripAppPrefix(r.URL.Path, a.config.ID)
	if p != "/api" && !strings.HasPrefix(p, "/api/") {
		if !a.dev {
			http.NotFound(w, r)
			return
		}
		a.serveStatic(w, r, p)
		return
	}
	if r.Method == http.MethodOptions {
		if err := tosapp.WritePreflight(w, r, []string{"GET", "POST", "OPTIONS"}); err != nil {
			writeFailure(w, err)
		}
		return
	}
	if !a.dev {
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		if _, err := tosapp.Authenticate(r.WithContext(ctx), a.verify); err != nil {
			writeFailure(w, err)
			return
		}
	}
	switch p {
	case "/api/info":
		if !requireMethod(w, r, http.MethodGet) {
			return
		}
		mode := "tos"
		if a.dev {
			mode = "development"
		}
		tosapp.WriteJSON(w, 200, map[string]string{"id": a.config.ID, "version": a.config.Version, "mode": mode})
	case "/api/files/list", "/api/files/stat":
		a.serveFiles(w, r, p)
	case "/api/checksum":
		a.serveChecksum(w, r)
	case "/api/manifest/parse":
		a.serveManifest(w, r)

	default:
		writeFailure(w, &apiError{404, "ENDPOINT_NOT_FOUND"})
	}
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeFailure(w, &apiError{405, "METHOD_NOT_ALLOWED"})
	return false
}

func (a *application) serveStatic(w http.ResponseWriter, r *http.Request, p string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeFailure(w, &apiError{405, "METHOD_NOT_ALLOWED"})
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'self'; object-src 'none'; base-uri 'self'")
	file := strings.TrimPrefix(path.Clean("/"+p), "/")
	if file == "" {
		file = "index.html"
	}
	fs := http.Dir(a.web)
	f, err := fs.Open(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	if file == "index.html" {
		w.Header().Set("Cache-Control", "no-store")
	}
	http.ServeContent(w, r, file, info.ModTime(), f)
}

func (a *application) serveChecksum(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Path       string   `json:"path"`
		Algorithms []string `json:"algorithms"`
	}
	if tosapp.DecodeJSON(w, r, &body, 16384) != nil {
		writeFailure(w, &apiError{400, "REQUEST_INVALID"})
		return
	}
	hashes, err := newHashes(body.Algorithms)
	if err != nil {
		writeFailure(w, err)
		return
	}
	// Reject overload instead of queueing authenticated requests indefinitely.
	if a.slots != nil {
		select {
		case a.slots <- struct{}{}:
			defer func() { <-a.slots }()
		default:
			writeFailure(w, &apiError{429, "CHECKSUM_BUSY"})
			return
		}
	}
	// Large NAS files can take longer than the shared server's 60-second default.
	// The browser request remains cancellable, and hashing checks context per block.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(24 * time.Hour))
	f, err := a.openFile(r, body.Path, -1)
	if err != nil {
		writeFailure(w, err)
		return
	}
	defer f.body.Close()
	result, err := hashFile(r.Context(), io.LimitReader(f.body, f.size+1), hashes)
	if err == nil {
		err = f.verify(result.Size)
	}
	if err != nil {
		writeFailure(w, err)
		return
	}
	result.Path = body.Path
	tosapp.WriteJSON(w, 200, result)
}
func (a *application) serveManifest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var body struct {
		Path      string `json:"path"`
		Content   string `json:"content"`
		Base      string `json:"base"`
		Algorithm string `json:"algorithm"`
	}
	if tosapp.DecodeJSON(w, r, &body, maxManifestSize+16384) != nil {
		writeFailure(w, &apiError{400, "REQUEST_INVALID"})
		return
	}
	if body.Path != "" {
		if body.Content != "" || body.Base != "" {
			writeFailure(w, &apiError{400, "REQUEST_INVALID"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		f, err := a.openFile(r.WithContext(ctx), body.Path, maxManifestSize)
		if err != nil {
			writeFailure(w, err)
			return
		}
		defer f.body.Close()
		content, err := io.ReadAll(io.LimitReader(f.body, f.size+1))
		if err != nil {
			writeFailure(w, &apiError{409, "FILE_READ_FAILED"})
			return
		}
		if err := f.verify(int64(len(content))); err != nil {
			writeFailure(w, err)
			return
		}
		body.Content = string(content)
		body.Base = path.Dir(body.Path)
	}
	if body.Base == "" || !strings.HasPrefix(body.Base, "/") || path.Clean(body.Base) != body.Base {
		writeFailure(w, &apiError{400, "FILE_INVALID_PATH"})
		return
	}
	result, err := parseManifest(body.Content, body.Algorithm, body.Base)
	if err != nil {
		writeFailure(w, err)
		return
	}
	tosapp.WriteJSON(w, 200, result)
}
