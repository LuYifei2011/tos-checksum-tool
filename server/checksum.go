package main

import (
	"bufio"
	"context"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"hash"
	"io"
	"path"
	"strings"
	"unicode/utf8"
)

var algorithmNames = []string{"sha256", "sha512", "sha384", "sha224", "sha1", "md5"}

func newDigest(algorithm string) hash.Hash {
	switch algorithm {
	case "md5":
		return md5.New()
	case "sha1":
		return sha1.New()
	case "sha224":
		return sha256.New224()
	case "sha256":
		return sha256.New()
	case "sha384":
		return sha512.New384()
	case "sha512":
		return sha512.New()
	}
	return nil
}

type hashResult struct {
	Path    string            `json:"path"`
	Size    int64             `json:"size"`
	Digests map[string]string `json:"digests"`
}

func newHashes(algorithms []string) (map[string]hash.Hash, error) {
	if len(algorithms) == 0 || len(algorithms) > len(algorithmNames) {
		return nil, &apiError{400, "ALGORITHM_INVALID"}
	}
	hashes := make(map[string]hash.Hash)
	for _, name := range algorithms {
		h := newDigest(name)
		if h == nil || hashes[name] != nil {
			return nil, &apiError{400, "ALGORITHM_INVALID"}
		}
		hashes[name] = h
	}
	return hashes, nil
}

func hashFile(ctx context.Context, f io.Reader, hashes map[string]hash.Hash) (*hashResult, error) {
	buffer := make([]byte, 1<<20)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := f.Read(buffer)
		if n > 0 {
			for _, h := range hashes {
				_, _ = h.Write(buffer[:n])
			}
			total += int64(n)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, &apiError{409, "FILE_READ_FAILED"}
		}
	}
	result := &hashResult{Size: total, Digests: make(map[string]string)}
	for name, h := range hashes {
		result.Digests[name] = hex.EncodeToString(h.Sum(nil))
	}
	return result, nil
}

type manifestEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Expected string `json:"expected"`
}
type manifestResult struct {
	Algorithm string          `json:"algorithm"`
	Base      string          `json:"base"`
	Entries   []manifestEntry `json:"entries"`
}

const maxManifestSize = 4 << 20

// GNU untagged format: hex digest, space, binary/text marker, filename.
func parseManifest(content, algorithm, base string) (*manifestResult, error) {
	h := newDigest(algorithm)
	if h == nil {
		return nil, &apiError{400, "ALGORITHM_INVALID"}
	}
	if len(content) > maxManifestSize {
		return nil, &apiError{413, "MANIFEST_TOO_LARGE"}
	}
	if !utf8.ValidString(content) {
		return nil, &apiError{400, "MANIFEST_INVALID"}
	}
	result := &manifestResult{Algorithm: algorithm, Base: base, Entries: []manifestEntry{}}
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(content, "\ufeff")))
	scanner.Buffer(make([]byte, 4096), 64<<10)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		escaped := strings.HasPrefix(line, "\\")
		if escaped {
			line = line[1:]
		}
		width := h.Size() * 2
		if len(line) < width+3 || line[width] != ' ' || (line[width+1] != ' ' && line[width+1] != '*') {
			return nil, &apiError{400, "MANIFEST_INVALID"}
		}
		digest := line[:width]
		if _, err := hex.DecodeString(digest); err != nil {
			return nil, &apiError{400, "MANIFEST_INVALID"}
		}
		name := line[width+2:]
		if escaped {
			var out strings.Builder
			for i := 0; i < len(name); i++ {
				if name[i] != '\\' {
					out.WriteByte(name[i])
					continue
				}
				i++
				if i >= len(name) {
					return nil, &apiError{400, "MANIFEST_INVALID"}
				}
				switch name[i] {
				case '\\':
					out.WriteByte('\\')
				case 'n':
					out.WriteByte('\n')
				case 'r':
					out.WriteByte('\r')
				default:
					return nil, &apiError{400, "MANIFEST_INVALID"}
				}
			}
			name = out.String()
		}
		// Manifests cannot direct reads outside their selected base directory.
		if name == "" || name == "-" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || strings.ContainsRune(name, 0) {
			return nil, &apiError{400, "MANIFEST_UNSAFE_PATH"}
		}
		for _, part := range strings.Split(name, "/") {
			if part == ".." {
				return nil, &apiError{400, "MANIFEST_UNSAFE_PATH"}
			}
		}
		clean := path.Clean(name)
		if clean == "." || seen[clean] {
			return nil, &apiError{400, "MANIFEST_INVALID"}
		}
		seen[clean] = true
		result.Entries = append(result.Entries, manifestEntry{Name: clean, Path: path.Join(base, clean), Expected: strings.ToLower(digest)})
		if len(result.Entries) > 10000 {
			return nil, &apiError{413, "MANIFEST_TOO_LARGE"}
		}
	}
	if scanner.Err() != nil || len(result.Entries) == 0 {
		return nil, &apiError{400, "MANIFEST_INVALID"}
	}
	return result, nil
}
