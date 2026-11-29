// SPDX-License-Identifier: AGPL-3.0-or-later

// Package web holds the templates and static files, embedded in the binary.
package web

import "embed"

// FS holds templates/ and static/.
//
//go:embed templates static
var FS embed.FS
