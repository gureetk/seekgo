// SPDX-License-Identifier: AGPL-3.0-or-later

package full

// A minimal HTTP/3 server for the tests, on golang.org/x/net/quic. The
// fork of quic-go inside azuretls-client is client-only, and x/net's own
// HTTP/3 package is internal. This one is enough for a test: no dynamic
// QPACK table (it advertises none, so clients may not use one), no push,
// one request per stream, and the whole response buffered.

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2/hpack"
	"golang.org/x/net/quic"
)

// HTTP/3 frame and stream types (RFC 9114).
const (
	h3FrameData     = 0x00
	h3FrameHeaders  = 0x01
	h3FrameSettings = 0x04
	h3StreamControl = 0x00
)

// startH3 starts an HTTP/3 server on localhost with cert. It
// returns the base URL with the host name localhost, because
// azuretls-client sends nothing over HTTP/3 to an IP address.
//
// Under the race detector the HTTP/3 tests are skipped: slowed down that
// much, the client's QUIC stack (uquic-go) times out or fails an internal
// check in about one run in seven. CI runs them again without -race.
func startH3(t *testing.T, cert tls.Certificate) string {
	t.Helper()
	if raceEnabled {
		t.Skip("HTTP/3 tests run without the race detector; CI has a separate step for them")
	}
	ep, err := quic.Listen("udp4", "127.0.0.1:0", &quic.Config{
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"h3"},
			MinVersion:   tls.VersionTLS13,
		},
		MaxIdleTimeout: 30 * time.Second,
		// x/net's default is 10 s. The tests' first request waits
		// firstH3Deadline, so the server waits at least as long.
		HandshakeTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	h := echoHandler(func(r *http.Request) string { return r.Proto })
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for {
			c, err := ep.Accept(ctx)
			if err != nil {
				return
			}
			go serveH3Conn(ctx, c, h)
		}
	}()
	t.Cleanup(func() {
		cancel()
		closeCtx, done := context.WithTimeout(context.Background(), time.Second)
		defer done()
		ep.Close(closeCtx)
	})
	return "https://localhost:" + strconv.Itoa(int(ep.LocalAddr().Port()))
}

func serveH3Conn(ctx context.Context, c *quic.Conn, h http.Handler) {
	ctrl, err := c.NewSendOnlyStream(ctx)
	if err != nil {
		return
	}
	// Control stream: its type, then an empty SETTINGS frame.
	ctrl.Write([]byte{h3StreamControl, h3FrameSettings, 0})
	ctrl.Flush()
	for {
		st, err := c.AcceptStream(ctx)
		if err != nil {
			return
		}
		if st.IsReadOnly() {
			// The client's control and QPACK streams: nothing to act on.
			go io.Copy(io.Discard, st)
			continue
		}
		go serveH3Stream(st, h)
	}
}

func serveH3Stream(st *quic.Stream, h http.Handler) {
	defer st.CloseRead()
	var fields [][2]string
	var body []byte
	for {
		typ, payload, err := readH3Frame(st)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			st.Reset(0x0101) // H3_GENERAL_PROTOCOL_ERROR
			return
		}
		switch typ {
		case h3FrameHeaders:
			if fields != nil {
				continue // trailers
			}
			if fields, err = decodeQPACK(payload); err != nil {
				st.Reset(0x0200) // QPACK_DECOMPRESSION_FAILED
				return
			}
		case h3FrameData:
			body = append(body, payload...)
		}
	}

	var method, scheme, authority, path string
	header := http.Header{}
	var cookies []string
	for _, f := range fields {
		switch f[0] {
		case ":method":
			method = f[1]
		case ":scheme":
			scheme = f[1]
		case ":authority":
			authority = f[1]
		case ":path":
			path = f[1]
		case "cookie":
			cookies = append(cookies, f[1])
		default:
			header.Add(f[0], f[1])
		}
	}
	if len(cookies) > 0 {
		header.Set("Cookie", strings.Join(cookies, "; "))
	}
	req, err := http.NewRequest(method, scheme+"://"+authority+path, bytes.NewReader(body))
	if err != nil {
		st.Reset(0x0101)
		return
	}
	req.Header = header
	req.Host = authority
	req.Proto, req.ProtoMajor, req.ProtoMinor = "HTTP/3.0", 3, 0
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	out := encodeQPACK(rec.Code, rec.Header())
	frame := appendVarint(nil, h3FrameHeaders)
	frame = appendVarint(frame, uint64(len(out)))
	frame = append(frame, out...)
	data := rec.Body.Bytes()
	frame = appendVarint(frame, h3FrameData)
	frame = appendVarint(frame, uint64(len(data)))
	if _, err := st.Write(frame); err != nil {
		return
	}
	if _, err := st.Write(data); err != nil {
		return
	}
	st.CloseWrite()
}

func readH3Frame(st *quic.Stream) (uint64, []byte, error) {
	typ, err := readVarint(st)
	if err != nil {
		return 0, nil, err
	}
	n, err := readVarint(st)
	if err != nil {
		return 0, nil, unexpectedEOF(err)
	}
	if n > 16<<20 {
		return 0, nil, errors.New("h3: frame too large")
	}
	p := make([]byte, n)
	if _, err := io.ReadFull(st, p); err != nil {
		return 0, nil, unexpectedEOF(err)
	}
	return typ, p, nil
}

func unexpectedEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// readVarint reads a QUIC variable-length integer (RFC 9000 section 16).
func readVarint(r io.ByteReader) (uint64, error) {
	b, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	n := 1 << (b >> 6)
	v := uint64(b & 0x3f)
	for i := 1; i < n; i++ {
		b, err := r.ReadByte()
		if err != nil {
			return 0, unexpectedEOF(err)
		}
		v = v<<8 | uint64(b)
	}
	return v, nil
}

func appendVarint(b []byte, v uint64) []byte {
	switch {
	case v < 1<<6:
		return append(b, byte(v))
	case v < 1<<14:
		return append(b, 0x40|byte(v>>8), byte(v))
	case v < 1<<30:
		return append(b, 0x80|byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
	default:
		return append(b, 0xc0|byte(v>>56), byte(v>>48), byte(v>>40), byte(v>>32),
			byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
	}
}

// QPACK prefixed integers and string literals (RFC 9204 section 4.1).

func readPrefixInt(p []byte, n uint) (uint64, []byte, error) {
	if len(p) == 0 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	max := uint64(1)<<n - 1
	v := uint64(p[0]) & max
	p = p[1:]
	if v < max {
		return v, p, nil
	}
	for m := uint(0); m < 63; m += 7 {
		if len(p) == 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		b := p[0]
		p = p[1:]
		v += uint64(b&0x7f) << m
		if b&0x80 == 0 {
			return v, p, nil
		}
	}
	return 0, nil, errors.New("qpack: integer too large")
}

func appendPrefixInt(b []byte, flags byte, n uint, v uint64) []byte {
	max := uint64(1)<<n - 1
	if v < max {
		return append(b, flags|byte(v))
	}
	b = append(b, flags|byte(max))
	v -= max
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

// readString reads a string literal whose length has an n-bit prefix and
// whose Huffman flag is the bit just above it.
func readString(p []byte, n uint) (string, []byte, error) {
	if len(p) == 0 {
		return "", nil, io.ErrUnexpectedEOF
	}
	huffman := p[0]&(1<<n) != 0
	l, p, err := readPrefixInt(p, n)
	if err != nil {
		return "", nil, err
	}
	if uint64(len(p)) < l {
		return "", nil, io.ErrUnexpectedEOF
	}
	s, p := p[:l], p[l:]
	if !huffman {
		return string(s), p, nil
	}
	d, err := hpack.HuffmanDecodeToString(s)
	return d, p, err
}

func decodeQPACK(p []byte) ([][2]string, error) {
	ric, p, err := readPrefixInt(p, 8)
	if err != nil {
		return nil, err
	}
	if ric != 0 {
		return nil, errors.New("qpack: dynamic table used without capacity")
	}
	if _, p, err = readPrefixInt(p, 7); err != nil {
		return nil, err
	}
	var out [][2]string
	for len(p) > 0 {
		b := p[0]
		switch {
		case b&0x80 != 0: // indexed field line
			if b&0x40 == 0 {
				return nil, errors.New("qpack: dynamic index")
			}
			var idx uint64
			if idx, p, err = readPrefixInt(p, 6); err != nil {
				return nil, err
			}
			if idx >= uint64(len(qpackStatic)) {
				return nil, fmt.Errorf("qpack: static index %d", idx)
			}
			out = append(out, qpackStatic[idx])
		case b&0x40 != 0: // literal with name reference
			if b&0x10 == 0 {
				return nil, errors.New("qpack: dynamic name reference")
			}
			var idx uint64
			if idx, p, err = readPrefixInt(p, 4); err != nil {
				return nil, err
			}
			if idx >= uint64(len(qpackStatic)) {
				return nil, fmt.Errorf("qpack: static index %d", idx)
			}
			var v string
			if v, p, err = readString(p, 7); err != nil {
				return nil, err
			}
			out = append(out, [2]string{qpackStatic[idx][0], v})
		case b&0x20 != 0: // literal with literal name
			var name, v string
			if name, p, err = readString(p, 3); err != nil {
				return nil, err
			}
			if v, p, err = readString(p, 7); err != nil {
				return nil, err
			}
			out = append(out, [2]string{name, v})
		default:
			return nil, errors.New("qpack: post-base reference")
		}
	}
	return out, nil
}

// encodeQPACK writes a response field section with literal names only.
func encodeQPACK(status int, h http.Header) []byte {
	b := []byte{0, 0} // required insert count 0, base 0
	field := func(name, value string) {
		b = appendPrefixInt(b, 0x20, 3, uint64(len(name)))
		b = append(b, name...)
		b = appendPrefixInt(b, 0, 7, uint64(len(value)))
		b = append(b, value...)
	}
	field(":status", strconv.Itoa(status))
	for k, vs := range h {
		for _, v := range vs {
			field(strings.ToLower(k), v)
		}
	}
	return b
}

// qpackStatic is the QPACK static table, RFC 9204 Appendix A.
var qpackStatic = [][2]string{
	{":authority", ""},
	{":path", "/"},
	{"age", "0"},
	{"content-disposition", ""},
	{"content-length", "0"},
	{"cookie", ""},
	{"date", ""},
	{"etag", ""},
	{"if-modified-since", ""},
	{"if-none-match", ""},
	{"last-modified", ""},
	{"link", ""},
	{"location", ""},
	{"referer", ""},
	{"set-cookie", ""},
	{":method", "CONNECT"},
	{":method", "DELETE"},
	{":method", "GET"},
	{":method", "HEAD"},
	{":method", "OPTIONS"},
	{":method", "POST"},
	{":method", "PUT"},
	{":scheme", "http"},
	{":scheme", "https"},
	{":status", "103"},
	{":status", "200"},
	{":status", "304"},
	{":status", "404"},
	{":status", "503"},
	{"accept", "*/*"},
	{"accept", "application/dns-message"},
	{"accept-encoding", "gzip, deflate, br"},
	{"accept-ranges", "bytes"},
	{"access-control-allow-headers", "cache-control"},
	{"access-control-allow-headers", "content-type"},
	{"access-control-allow-origin", "*"},
	{"cache-control", "max-age=0"},
	{"cache-control", "max-age=2592000"},
	{"cache-control", "max-age=604800"},
	{"cache-control", "no-cache"},
	{"cache-control", "no-store"},
	{"cache-control", "public, max-age=31536000"},
	{"content-encoding", "br"},
	{"content-encoding", "gzip"},
	{"content-type", "application/dns-message"},
	{"content-type", "application/javascript"},
	{"content-type", "application/json"},
	{"content-type", "application/x-www-form-urlencoded"},
	{"content-type", "image/gif"},
	{"content-type", "image/jpeg"},
	{"content-type", "image/png"},
	{"content-type", "text/css"},
	{"content-type", "text/html; charset=utf-8"},
	{"content-type", "text/plain"},
	{"content-type", "text/plain;charset=utf-8"},
	{"range", "bytes=0-"},
	{"strict-transport-security", "max-age=31536000"},
	{"strict-transport-security", "max-age=31536000; includesubdomains"},
	{"strict-transport-security", "max-age=31536000; includesubdomains; preload"},
	{"vary", "accept-encoding"},
	{"vary", "origin"},
	{"x-content-type-options", "nosniff"},
	{"x-xss-protection", "1; mode=block"},
	{":status", "100"},
	{":status", "204"},
	{":status", "206"},
	{":status", "302"},
	{":status", "400"},
	{":status", "403"},
	{":status", "421"},
	{":status", "425"},
	{":status", "500"},
	{"accept-language", ""},
	{"access-control-allow-credentials", "FALSE"},
	{"access-control-allow-credentials", "TRUE"},
	{"access-control-allow-headers", "*"},
	{"access-control-allow-methods", "get"},
	{"access-control-allow-methods", "get, post, options"},
	{"access-control-allow-methods", "options"},
	{"access-control-expose-headers", "content-length"},
	{"access-control-request-headers", "content-type"},
	{"access-control-request-method", "get"},
	{"access-control-request-method", "post"},
	{"alt-svc", "clear"},
	{"authorization", ""},
	{"content-security-policy", "script-src 'none'; object-src 'none'; base-uri 'none'"},
	{"early-data", "1"},
	{"expect-ct", ""},
	{"forwarded", ""},
	{"if-range", ""},
	{"origin", ""},
	{"purpose", "prefetch"},
	{"server", ""},
	{"timing-allow-origin", "*"},
	{"upgrade-insecure-requests", "1"},
	{"user-agent", ""},
	{"x-forwarded-for", ""},
	{"x-frame-options", "deny"},
	{"x-frame-options", "sameorigin"},
}

func TestQPACKRoundTrip(t *testing.T) {
	if len(qpackStatic) != 99 {
		t.Fatalf("static table has %d entries, want 99", len(qpackStatic))
	}
	h := http.Header{"Content-Type": {"text/html"}, "Set-Cookie": {"a=1", "b=2"}}
	got, err := decodeQPACK(encodeQPACK(200, h))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0] != [2]string{":status", "200"} {
		t.Errorf("got %v", got)
	}
	// Indexed :method GET (17), name ref :path (1) with a Huffman value.
	huff := hpack.AppendHuffmanString(nil, "/search?q=x")
	p := []byte{0, 0, 0xc0 | 17}
	p = appendPrefixInt(p, 0x50, 4, 1)
	p = appendPrefixInt(p, 0x80, 7, uint64(len(huff)))
	p = append(p, huff...)
	got, err = decodeQPACK(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != [2]string{":method", "GET"} || got[1] != [2]string{":path", "/search?q=x"} {
		t.Errorf("got %v", got)
	}
	if v := appendVarint(nil, 16383); len(v) != 2 {
		t.Errorf("varint 16383: %x", v)
	}
	n, err := readVarint(bytes.NewReader(appendVarint(nil, 1<<40)))
	if err != nil || n != 1<<40 {
		t.Errorf("varint 2^40: %d %v", n, err)
	}
}
