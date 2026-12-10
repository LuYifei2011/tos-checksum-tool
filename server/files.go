package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	tosapp "github.com/LuYifei2011/tos-app-kit/go"
	nasfiles "github.com/LuYifei2011/tos-app-kit/go/files"
	"golang.org/x/sys/unix"
)

// Open every component without following symlinks. O_NONBLOCK prevents a FIFO
// from blocking before the regular-file check. No application writes occur.
func openNoLinks(filename string) (*os.File, error) {
	if !utf8.ValidString(filename) || !strings.HasPrefix(filename, "/") || path.Clean(filename) != filename || strings.ContainsRune(filename, 0) {
		return nil, &apiError{400, "FILE_INVALID_PATH"}
	}
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(strings.TrimPrefix(filename, "/"), "/")
	for i, part := range parts {
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if i < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, part, flags, 0)
		unix.Close(fd)
		if e != nil {
			if errors.Is(e, unix.ENOENT) {
				return nil, &apiError{404, "FILE_NOT_FOUND"}
			}
			return nil, &apiError{409, "FILE_ACCESS_DENIED"}
		}
		fd = next
	}
	return os.NewFile(uintptr(fd), filename), nil
}

// Adapt the published file service's HTTP authorization contract so browsing
// and actual reads use the same per-request TOS permission checks.
type fileResponse struct {
	header http.Header
	status int
	bytes.Buffer
}

func (w *fileResponse) Header() http.Header    { return w.header }
func (w *fileResponse) WriteHeader(status int) { w.status = status }
func (a *application) platformFiles(r *http.Request, action, filename string, out any) error {
	if a.files == nil {
		return &apiError{503, "FILE_SERVICE_UNAVAILABLE"}
	}
	req := r.Clone(r.Context())
	u := *r.URL
	u.Path = "/api/files/" + action
	u.RawQuery = ""
	if filename != "" {
		u.RawQuery = url.Values{"path": {filename}}.Encode()
	}
	req.URL = &u
	req.Method = http.MethodGet
	req.Body = nil
	w := &fileResponse{header: make(http.Header), status: 200}
	a.files.ServeHTTP(w, req)
	if w.status != 200 {
		var response struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(w.Bytes(), &response) != nil || response.Code == "" {
			return &apiError{502, "FILE_UPSTREAM_INVALID"}
		}
		return &apiError{w.status, response.Code}
	}
	if json.Unmarshal(w.Bytes(), out) != nil {
		return &apiError{502, "FILE_UPSTREAM_INVALID"}
	}
	return nil
}
func (a *application) checkDevPath(filename string) error {
	if a.devRoot == "" || (filename != a.devRoot && !strings.HasPrefix(filename, a.devRoot+"/")) {
		return &apiError{409, "FILE_ACCESS_DENIED"}
	}
	return nil
}

func (a *application) fileStat(r *http.Request, filename string) (*nasfiles.Entry, error) {
	var stat nasfiles.StatResult
	if err := a.platformFiles(r, "stat", filename, &stat); err != nil {
		return nil, err
	}
	entry := stat.Entry
	if entry == nil {
		return nil, &apiError{404, "FILE_NOT_FOUND"}
	}
	if entry.Kind != "file" {
		return nil, &apiError{409, "FILE_NOT_REGULAR"}
	}
	if entry.Path != filename || entry.Size == nil || *entry.Size < 0 {
		return nil, &apiError{502, "FILE_UPSTREAM_INVALID"}
	}
	return entry, nil
}

type fileInput struct {
	body    io.ReadCloser
	size    int64
	recheck func() error
}

func (f *fileInput) verify(n int64) error {
	if n != f.size {
		return &apiError{409, "FILE_CHANGED"}
	}
	return f.recheck()
}

func (a *application) openFile(r *http.Request, filename string, maxSize int64) (*fileInput, error) {
	if a.dev {
		return a.openDevFile(filename, maxSize)
	}
	before, err := a.fileStat(r, filename)
	if err != nil {
		return nil, err
	}
	if maxSize >= 0 && *before.Size > maxSize {
		return nil, &apiError{413, "MANIFEST_TOO_LARGE"}
	}
	body, err := a.downloadFile(r, filename, *before.Size)
	if err != nil {
		return nil, err
	}
	return &fileInput{body: body, size: *before.Size, recheck: func() error {
		after, err := a.fileStat(r, filename)
		if err != nil {
			return err
		}
		if *before.Size != *after.Size || before.ModifiedAt != after.ModifiedAt {
			return &apiError{409, "FILE_CHANGED"}
		}
		return nil
	}}, nil
}

func (a *application) openDevFile(filename string, maxSize int64) (*fileInput, error) {
	if err := a.checkDevPath(filename); err != nil {
		return nil, err
	}
	f, err := openNoLinks(filename)
	if err != nil {
		return nil, err
	}
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() {
		f.Close()
		return nil, &apiError{409, "FILE_NOT_REGULAR"}
	}
	if maxSize >= 0 && before.Size() > maxSize {
		f.Close()
		return nil, &apiError{413, "MANIFEST_TOO_LARGE"}
	}
	return &fileInput{body: f, size: before.Size(), recheck: func() error {
		current, err := openNoLinks(filename)
		if err != nil {
			return err
		}
		defer current.Close()
		after, err := current.Stat()
		if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return &apiError{409, "FILE_CHANGED"}
		}
		return nil
	}}, nil
}

func (a *application) serveFiles(w http.ResponseWriter, r *http.Request, p string) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	if !a.dev {
		if a.files == nil {
			writeFailure(w, &apiError{503, "FILE_SERVICE_UNAVAILABLE"})
			return
		}
		a.files.ServeHTTP(w, r)
		return
	}
	filename := r.URL.Query().Get("path")
	if filename == "" && p == "/api/files/list" {
		entries := []nasfiles.Entry{}
		if a.devRoot != "" {
			entries = append(entries, nasfiles.Entry{Path: a.devRoot, Name: path.Base(a.devRoot), Kind: "directory"})
		}
		tosapp.WriteJSON(w, 200, nasfiles.Directory{Entries: entries})
		return
	}
	if err := a.checkDevPath(filename); err != nil {
		writeFailure(w, err)
		return
	}
	f, err := openNoLinks(filename)
	if err != nil {
		writeFailure(w, err)
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		writeFailure(w, &apiError{409, "FILE_READ_FAILED"})
		return
	}
	entry := localEntry(filename, stat)
	if p == "/api/files/stat" {
		tosapp.WriteJSON(w, 200, nasfiles.StatResult{Entry: &entry})
		return
	}
	if !stat.IsDir() {
		writeFailure(w, &apiError{409, "FILE_NOT_DIRECTORY"})
		return
	}
	children, err := f.ReadDir(10001)
	if err != nil && !errors.Is(err, io.EOF) {
		writeFailure(w, &apiError{409, "FILE_READ_FAILED"})
		return
	}
	if len(children) > 10000 {
		writeFailure(w, &apiError{413, "FILE_TOO_MANY_ENTRIES"})
		return
	}
	entries := []nasfiles.Entry{}
	for _, child := range children {
		info, e := child.Info()
		if e != nil || info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			continue
		}
		entries = append(entries, localEntry(path.Join(filename, child.Name()), info))
	}
	var parent *string
	if filename != a.devRoot {
		s := path.Dir(filename)
		parent = &s
	}
	tosapp.WriteJSON(w, 200, nasfiles.Directory{Directory: &entry, ParentPath: parent, Entries: entries})
}
func localEntry(filename string, stat os.FileInfo) nasfiles.Entry {
	kind := "file"
	if stat.IsDir() {
		kind = "directory"
	}
	size := stat.Size()
	return nasfiles.Entry{Path: filename, Name: path.Base(filename), Kind: kind, Size: &size, ModifiedAt: stat.ModTime().UTC().Format("2006-01-02T15:04:05Z")}
}
