package git

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// IsID recognizes a full SHA-1 or SHA-256 object name.
func IsID(id string) bool {
	return (len(id) == 40 || len(id) == 64) && strings.Trim(id, "0123456789abcdef") == ""
}

// TreeEntry looks up one filename in the binary content of a tree. The
// enclosing tree's hex ID determines the width of each raw object ID.
func TreeEntry(tree []byte, hexWidth int, name string) (string, bool) {
	if hexWidth != 40 && hexWidth != 64 {
		return "", false
	}
	size := hexWidth / 2
	for len(tree) > 0 {
		entry, after, ok := bytes.Cut(tree, []byte{0})
		if !ok || len(after) < size {
			return "", false
		}
		_, file, ok := bytes.Cut(entry, []byte(" "))
		if !ok {
			return "", false
		}
		if string(file) == name {
			return hex.EncodeToString(after[:size]), true
		}
		tree = after[size:]
	}
	return "", false
}

// The inflater has a large sliding window. Reuse it across small objects.
var inflaters sync.Pool

// LooseObject reads a loose object from the common Git directory. Callers
// fall back to Git for packed, missing or malformed objects.
func LooseObject(commonDir, id string) (kind string, content []byte, ok bool) {
	if !IsID(id) {
		return "", nil, false
	}
	file, err := os.Open(filepath.Join(commonDir, "objects", id[:2], id[2:]))
	if err != nil {
		return "", nil, false
	}
	defer file.Close()
	z, _ := inflaters.Get().(io.ReadCloser)
	if z == nil {
		z, err = zlib.NewReader(file)
	} else {
		err = z.(zlib.Resetter).Reset(file, nil)
	}
	if err != nil {
		return "", nil, false
	}
	data, err := io.ReadAll(z)
	if closeErr := z.Close(); err != nil || closeErr != nil {
		return "", nil, false
	}
	inflaters.Put(z)
	header, content, ok := bytes.Cut(data, []byte{0})
	if !ok {
		return "", nil, false
	}
	kind, size, ok := strings.Cut(string(header), " ")
	return kind, content, ok && size == strconv.Itoa(len(content))
}
