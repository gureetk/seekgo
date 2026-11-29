// SPDX-License-Identifier: AGPL-3.0-or-later

package full

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"fmt"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"

	"github.com/gureetk/seekgo/internal/netx"
)

// maxZstdWindow is the largest zstd window accepted, as for HTTP content
// coding in RFC 8878 section 3.1.1.1.2.
const maxZstdWindow = 8 << 20

// decodeBody decodes a body in the given Content-Encoding and reads it up
// to netx.MaxBodySize decoded bytes. Chrome asks for gzip, deflate, br and
// zstd, so all four are handled.
func decodeBody(raw io.Reader, encoding string) (body []byte, err error) {
	// klauspost/compress before v1.20.2 can panic on some malformed zstd
	// frames (GO-2026-6865). The release set has the fix; the base set in
	// go.mod cannot, because the fix needs Go 1.25. Either way, a bad body
	// must fail the request, not the process.
	defer func() {
		if p := recover(); p != nil {
			body, err = nil, fmt.Errorf("netx/full: decoding %s body: %v", encoding, p)
		}
	}()
	enc := strings.ToLower(strings.TrimSpace(encoding))
	var r io.Reader
	switch enc {
	case "", "identity":
		r = raw
	case "gzip", "x-gzip":
		zr, err := gzip.NewReader(raw)
		if err != nil {
			return nil, fmt.Errorf("netx/full: gzip: %w", err)
		}
		defer zr.Close()
		r = zr
	case "deflate":
		// Servers send either zlib (as the RFC says) or raw deflate.
		br := bufio.NewReader(raw)
		if isZlib(br) {
			zr, err := zlib.NewReader(br)
			if err != nil {
				return nil, fmt.Errorf("netx/full: deflate: %w", err)
			}
			defer zr.Close()
			r = zr
		} else {
			fr := flate.NewReader(br)
			defer fr.Close()
			r = fr
		}
	case "br":
		r = brotli.NewReader(raw)
	case "zstd":
		zr, err := zstd.NewReader(raw,
			zstd.WithDecoderConcurrency(1),
			zstd.WithDecoderMaxWindow(maxZstdWindow),
			zstd.WithDecoderMaxMemory(netx.MaxBodySize+maxZstdWindow))
		if err != nil {
			return nil, fmt.Errorf("netx/full: zstd: %w", err)
		}
		defer zr.Close()
		r = zr
	default:
		return nil, fmt.Errorf("netx/full: unsupported Content-Encoding %q", encoding)
	}
	return netx.ReadCapped(r, netx.MaxBodySize)
}

// isZlib reports whether the stream starts with a zlib header.
func isZlib(br *bufio.Reader) bool {
	h, err := br.Peek(2)
	if err != nil {
		return false
	}
	return h[0]&0x0f == 8 && (uint16(h[0])<<8|uint16(h[1]))%31 == 0
}
