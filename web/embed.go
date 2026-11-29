// SPDX-License-Identifier: AGPL-3.0-or-later

// Package web holds the templates, static files and message catalogs,
// embedded in the binary.
package web

import "embed"

// FS holds templates/, static/ and locales/.
//
//go:embed templates static locales
var FS embed.FS
