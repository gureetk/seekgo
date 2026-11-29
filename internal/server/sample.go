// SPDX-License-Identifier: AGPL-3.0-or-later

package server

import "context"

// sampleSearch returns the design canvas's sample results for any query and
// page, so the results screen can be built and viewed before M5 wires in
// the engines. It sends nothing anywhere.
func sampleSearch(_ context.Context, _ string, _ int) (webPage, error) {
	return webPage{
		Results: []webResult{
			{
				URL:     "https://pkg.go.dev/embed",
				Title:   "embed package - Go Packages",
				Content: "Standard library package for including files and whole directory trees in a compiled Go program with the go:embed directive, exposed through the embed.FS type.",
			},
			{
				URL:     "https://blog.example/go-embed-static",
				Title:   "Serving static files from an embedded filesystem",
				Content: "Walk through embedding a build output folder and serving it with http.FileServer, including how to strip the path prefix so URLs stay clean.",
			},
			{
				URL:     "https://notes.example/single-binary-assets",
				Title:   "Ship templates and assets inside one Go binary",
				Content: "Why a single static binary is easier to deploy, and how to embed HTML templates, CSS and icons so nothing external is needed at runtime.",
			},
			{
				URL:     "https://forum.example/t/embed-pattern-errors",
				Title:   "go:embed pattern matches no files: what it means",
				Content: "The usual causes of this build error, from hidden files being skipped to patterns that point outside the module directory.",
			},
			{
				URL:     "https://dev.example/static-site-server",
				Title:   "A static file server in under 100 lines of Go",
				Content: "A small server that embeds its assets, sets cache headers from the file hash and falls back to an index page for unknown paths.",
			},
			{
				URL:     "https://tutorials.example/embed-vs-bindata",
				Title:   "embed vs go-bindata: do you still need a code generator?",
				Content: "Compares the standard library approach with older asset generators on build time, binary size and developer workflow.",
			},
		},
		Infobox: &infobox{
			Title:   "Go (programming language)",
			Summary: "A statically typed, compiled language created at Google, known for simple syntax, built-in concurrency and fast builds.",
			Facts: []fact{
				{"first appeared", "2009"},
				{"designed by", "Robert Griesemer, Rob Pike, Ken Thompson"},
				{"typing", "static, strong"},
			},
			URL:    "https://en.wikipedia.org/wiki/Go_(programming_language)",
			Source: "wikipedia",
		},
		More: true,
	}, nil
}
