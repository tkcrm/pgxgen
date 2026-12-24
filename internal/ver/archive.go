package ver

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Only copy the exact regular binary into our staging directory. No archive
// paths, ownership, permissions or links are applied to the filesystem.
func extractBinary(ctx context.Context, archive io.Reader, entry string, destination io.Writer, bound limits) error {
	ctx, cancel := context.WithTimeout(ctx, bound.timeout)
	defer cancel()
	compressed := bufio.NewReader(contextReader{ctx, archive})
	gz, err := gzip.NewReader(compressed)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	gz.Multistream(false)
	expanded := &io.LimitedReader{R: contextReader{ctx, gz}, N: bound.bytes + 1}
	tr := tar.NewReader(expanded)
	found := false
	for {
		h, err := tr.Next()
		if expanded.N == 0 {
			return fmt.Errorf("expanded archive exceeds %d bytes", bound.bytes)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if strings.TrimPrefix(h.Name, "./") != entry {
			continue
		}
		if found {
			return fmt.Errorf("duplicate binary %q", entry)
		}
		if h.Typeflag != tar.TypeReg || h.Size <= 0 {
			return fmt.Errorf("expected a nonempty regular file for %q", entry)
		}
		if h.Size > bound.bytes {
			return fmt.Errorf("binary exceeds %d bytes", bound.bytes)
		}
		if _, err := io.Copy(destination, contextReader{ctx, tr}); err != nil {
			return err
		}
		found = true
	}
	// tar can end before the gzip footer. Check the full stream for
	// truncation, checksum errors and oversized decompressed data.
	if _, err := io.Copy(io.Discard, expanded); err != nil {
		return err
	}
	if expanded.N == 0 {
		return fmt.Errorf("expanded archive exceeds %d bytes", bound.bytes)
	}
	// BSD tar pads its compressed output to a complete block. No
	// additional gzip member or non-padding data belongs to this release.
	var block [4096]byte
	for {
		n, err := compressed.Read(block[:])
		if len(bytes.Trim(block[:n], "\x00")) > 0 {
			return errors.New("unexpected data after gzip stream")
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if !found {
		return fmt.Errorf("binary %q not found in archive", entry)
	}
	return ctx.Err()
}
