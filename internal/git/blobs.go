package git

import (
	"context"
	"fmt"
	"strconv"
	"strings"
)

// Blobs reads blob expressions in order with one Git process. Each response
// includes a newline after the exact number of bytes in the blob.
func (r Repository) Blobs(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var ask strings.Builder
	for _, id := range ids {
		if strings.ContainsAny(id, "\n\x00") {
			return nil, fmt.Errorf("invalid blob expression %q", id)
		}
		ask.WriteString(id)
		ask.WriteByte('\n')
	}
	out, err := r.output(ctx, nil, ask.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	return parseBlobs(out, len(ids))
}

func parseBlobs(out string, count int) ([]string, error) {
	blobs := make([]string, 0, count)
	for range count {
		header, data, ok := strings.Cut(out, "\n")
		fields := strings.Fields(header)
		if !ok || len(fields) != 3 || fields[1] != "blob" {
			return nil, fmt.Errorf("expected blob from git cat-file, got %q", header)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil || size < 0 || size >= len(data) || data[size] != '\n' {
			return nil, fmt.Errorf("invalid git cat-file frame for %q", header)
		}
		blobs = append(blobs, data[:size])
		out = data[size+1:]
	}
	if out != "" {
		return nil, fmt.Errorf("extra git cat-file output after %d blobs", count)
	}
	return blobs, nil
}
