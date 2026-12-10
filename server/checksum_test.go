package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestKnownDigests(t *testing.T) {
	expected := map[string]string{
		"md5":    "900150983cd24fb0d6963f7d28e17f72",
		"sha1":   "a9993e364706816aba3e25717850c26c9cd0d89d",
		"sha224": "23097d223405d8228642a477bda255b32aadbce4bda0b3f7e36c9da7",
		"sha256": "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad",
		"sha384": "cb00753f45a35e8bb5a03d699ac65007272c32ab0eded1631a8b605a43ff5bed8086072ba1e7cc2358baeca134c825a7",
		"sha512": "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f",
	}
	filename := filepath.Join(t.TempDir(), "abc")
	os.WriteFile(filename, []byte("abc"), 0600)
	f, err := os.Open(filename)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	hashes, err := newHashes(algorithmNames)
	if err != nil {
		t.Fatal(err)
	}
	result, err := hashFile(context.Background(), f, hashes)
	if err != nil {
		t.Fatal(err)
	}
	for algorithm, want := range expected {
		if result.Digests[algorithm] != want {
			t.Errorf("%s: %s", algorithm, result.Digests[algorithm])
		}
	}
	if result.Size != 3 {
		t.Fatal(result.Size)
	}
}
func TestHashCancellationAndAlgorithms(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "file")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	hashes, _ := newHashes([]string{"sha256"})
	if _, err := hashFile(ctx, f, hashes); err != context.Canceled {
		t.Fatal(err)
	}
	for _, names := range [][]string{nil, {"bad"}, {"sha256", "sha256"}} {
		if _, err := newHashes(names); err == nil {
			t.Fatal(names)
		}
	}
}
func TestManifestFormatsAndBoundaries(t *testing.T) {
	digest := strings.Repeat("a", 64)
	good := []string{digest + "  中文 文件.txt\n", "\ufeff# comment\r\n" + strings.ToUpper(digest) + " *sub/文件.bin\r\n", "\\" + digest + "  a\\nb.txt\n", digest + "  ./one.txt"}
	for _, content := range good {
		result, err := parseManifest(content, "sha256", "/Volume1/share")
		if err != nil || len(result.Entries) != 1 {
			t.Fatalf("%q: %v", content, err)
		}
	}
	for _, content := range []string{"", digest + " file", strings.Repeat("z", 64) + "  file", digest + "  ../outside", digest + "  /etc/passwd", digest + "  a/../b", digest + "  -", digest + "  file\n" + digest + "  ./file", "\\" + digest + "  a\\q", digest + "  a\\b", strings.Repeat("x", (4<<20)+1)} {
		if _, err := parseManifest(content, "sha256", "/Volume1/share"); err == nil {
			t.Fatalf("accepted %.100q", content)
		}
	}
	if _, err := parseManifest(digest+"  file", "md5", "/Volume1/share"); err == nil {
		t.Fatal("algorithm mismatch accepted")
	}
}
func localApp(t *testing.T) *application {
	a := testApp(t)
	a.dev = true
	a.devRoot, _ = filepath.EvalSymlinks(t.TempDir())
	a.slots = make(chan struct{}, 2)
	return a
}
func localRequestFor(method, endpoint, body string) *http.Request {
	r := httptest.NewRequest(method, "http://127.0.0.1:18947"+endpoint, strings.NewReader(body))
	r.Header.Set("Origin", "http://127.0.0.1:18947")
	return r
}
func TestChecksumAPIAndFilesystemBoundaries(t *testing.T) {
	a := localApp(t)
	filename := filepath.Join(a.devRoot, "file.txt")
	os.WriteFile(filename, []byte("abc"), 0600)
	os.Symlink(filename, filepath.Join(a.devRoot, "link"))
	os.Mkdir(filepath.Join(a.devRoot, "folder"), 0700)
	for _, test := range []struct {
		filename, algorithms string
		status               int
	}{
		{filename, `["sha256","md5"]`, 200},
		{filename, `["unknown"]`, 400},
		{filename, `[]`, 400},
		{filename, `["sha256","sha256"]`, 400},
		{filepath.Join(a.devRoot, "link"), `["sha256"]`, 409},
		{filepath.Join(a.devRoot, "folder"), `["sha256"]`, 409},
		{filepath.Join(a.devRoot, "folder", "..", "file.txt"), `["sha256"]`, 200},
		{"/etc/passwd", `["sha256"]`, 409},
		{a.devRoot + "/../outside", `["sha256"]`, 400},
	} {
		w := httptest.NewRecorder()
		body := fmt.Sprintf(`{"path":%q,"algorithms":%s}`, test.filename, test.algorithms)
		a.ServeHTTP(w, localRequestFor("POST", "/api/checksum", body))
		if w.Code != test.status {
			t.Fatalf("%s: %d %s", test.filename, w.Code, w.Body.String())
		}
	}
	// An intermediate symlink must be rejected, even when it targets the allowed root.
	os.Symlink(a.devRoot, filepath.Join(a.devRoot, "alias"))
	if f, err := openNoLinks(filepath.Join(a.devRoot, "alias", "file.txt")); err == nil {
		f.Close()
		t.Fatal("intermediate symlink accepted")
	}
	for _, body := range []string{`{"path":"x","algorithms":["sha256"],"extra":true}`, `{} {}`, strings.Repeat("x", 20000)} {
		w := httptest.NewRecorder()
		a.ServeHTTP(w, localRequestFor("POST", "/api/checksum", body))
		if w.Code != 400 {
			t.Fatal(w.Code)
		}
	}
	a.slots <- struct{}{}
	a.slots <- struct{}{}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, localRequestFor("POST", "/api/checksum", fmt.Sprintf(`{"path":%q,"algorithms":["sha256"]}`, filename)))
	if w.Code != 429 {
		t.Fatal(w.Code)
	}
}
func TestManifestAPI(t *testing.T) {
	a := localApp(t)
	digest := strings.Repeat("a", 64)
	filename := filepath.Join(a.devRoot, "checksums.sha256sum")
	os.WriteFile(filename, []byte(digest+"  sub/中文 文件.txt\n"), 0600)
	body, _ := json.Marshal(map[string]string{"path": filename, "algorithm": "sha256"})
	w := httptest.NewRecorder()
	a.ServeHTTP(w, localRequestFor("POST", "/api/manifest/parse", string(body)))
	var result manifestResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Entries[0].Path != filepath.Join(a.devRoot, "sub/中文 文件.txt") {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestGNUSumCompatibility(t *testing.T) {
	tool, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("GNU sha256sum unavailable")
	}
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	name := "中文 file.txt"
	os.WriteFile(filepath.Join(dir, name), []byte("abc"), 0600)
	cmd := exec.Command(tool, name)
	cmd.Dir = dir
	content, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseManifest(string(content), "sha256", dir)
	if err != nil {
		t.Fatal(err)
	}
	f, err := openNoLinks(parsed.Entries[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	hashes, _ := newHashes([]string{"sha256"})
	result, err := hashFile(context.Background(), f, hashes)
	if err != nil || result.Digests["sha256"] != parsed.Entries[0].Expected {
		t.Fatal(result, err)
	}
}

func TestProductionFileReads(t *testing.T) {
	const filename = "/Volume1/share/中 文+a&b.json"
	const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	manifest := digest + "  data.txt"
	for _, tc := range []struct {
		name, content, session                 string
		status, downloadStatus                 int
		code                                   string
		manifest, changed, truncated, envelope bool
	}{
		{name: "remote JSON attachment", content: "abc", session: "reader", status: 200, downloadStatus: 200},
		{name: "NAS manifest", content: manifest, session: "reader", status: 200, downloadStatus: 200, manifest: true},
		{name: "download denied", content: "abc", session: "restricted", status: 409, downloadStatus: 403, code: "FILE_ACCESS_DENIED"},
		{name: "session expired", content: "abc", session: "expired", status: 401, downloadStatus: 401, code: "TOS_SESSION_EXPIRED"},
		{name: "chunked download truncated", content: "abc", session: "reader", status: 409, downloadStatus: 200, truncated: true, code: "FILE_CHANGED"},
		{name: "metadata changed after download", content: "abc", session: "reader", status: 409, downloadStatus: 200, changed: true, code: "FILE_CHANGED"},
		{name: "JSON error instead of attachment", content: "{}", session: "reader", status: 502, downloadStatus: 200, envelope: true, code: "FILE_UPSTREAM_INVALID"},
		{name: "oversized manifest", content: strings.Repeat("x", maxManifestSize+1), session: "reader", status: 413, manifest: true, code: "MANIFEST_TOO_LARGE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			stats, downloads := 0, 0
			a.files = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/files/stat" || r.URL.Query().Get("path") != filename {
					t.Fatal("unexpected stat", r.URL)
				}
				stats++
				version := "before"
				if tc.changed && stats > 1 {
					version = "after"
				}
				fmt.Fprintf(w, `{"entry":{"path":%q,"kind":"file","size":%d,"modifiedAt":%q}}`, filename, len(tc.content), version)
			})
			a.downloadClient = &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
				downloads++
				if r.Method != "GET" || r.URL.Host != "127.0.0.1:8181" || r.URL.Path != "/v2/fileManage/fileDownload" || r.URL.Query().Get("paths") != filename || strings.Contains(r.URL.RawQuery, "+") {
					t.Fatal("unexpected download URL", r.URL)
				}
				for name, value := range map[string]string{"TMSESSNAME": tc.session, "userName": "nas-reader", "X-Csrf-Token": "csrf"} {
					if c, err := r.Cookie(name); err != nil || c.Value != value {
						t.Fatal("incorrect download identity", name)
					}
				}
				if len(r.Cookies()) != 3 || r.Header.Get("X-Csrf-Token") != "csrf" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Fatal("incorrect download headers")
				}
				header := make(http.Header)
				header.Set("Content-Type", "application/json")
				if !tc.envelope {
					header.Set("Content-Disposition", "attachment")
				}
				content := tc.content
				if tc.truncated {
					content = content[:1]
				}
				return &http.Response{StatusCode: tc.downloadStatus, ContentLength: -1, Header: header, Body: io.NopCloser(strings.NewReader(content))}, nil
			})}
			endpoint, body := "/api/checksum", fmt.Sprintf(`{"path":%q,"algorithms":["sha256"]}`, filename)
			if tc.manifest {
				endpoint, body = "/api/manifest/parse", fmt.Sprintf(`{"path":%q,"algorithm":"sha256"}`, filename)
			}
			r := request("POST", endpoint, body)
			r.Header.Set("Cookie", "TMSESSNAME="+tc.session+"; X-Csrf-Token=csrf; userName=nas-reader; unrelated=x")
			w := httptest.NewRecorder()
			a.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("HTTP %d: %s", w.Code, w.Body)
			}
			if tc.downloadStatus == 0 {
				if downloads != 0 {
					t.Fatal("oversized manifest downloaded")
				}
			} else if downloads != 1 {
				t.Fatalf("got %d downloads", downloads)
			}
			if tc.code != "" {
				var resp struct{ Code string }
				if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Code != tc.code {
					t.Fatal(w.Body)
				}
			} else if tc.manifest {
				var resp manifestResult
				if json.Unmarshal(w.Body.Bytes(), &resp) != nil || len(resp.Entries) != 1 || resp.Entries[0].Path != "/Volume1/share/data.txt" || resp.Entries[0].Expected != digest {
					t.Fatal(w.Body)
				}
			} else {
				var resp hashResult
				if json.Unmarshal(w.Body.Bytes(), &resp) != nil || resp.Digests["sha256"] != digest || resp.Size != 3 {
					t.Fatal(w.Body)
				}
			}
		})
	}
}
