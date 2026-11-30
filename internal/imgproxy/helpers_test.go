// SPDX-License-Identifier: AGPL-3.0-or-later

package imgproxy

import (
	"io"
	"log/slog"
)

func newTestLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// encodeEntry is a cache file as Put writes it: the image's Content-Type,
// a newline, then the image.
func encodeEntry(img *Image) []byte {
	out := make([]byte, 0, len(img.ContentType)+1+len(img.Body))
	out = append(out, img.ContentType...)
	out = append(out, '\n')
	return append(out, img.Body...)
}
