// SPDX-License-Identifier: AGPL-3.0-or-later

package search

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/gureetk/seekgo/internal/engine"
)

// runOf builds a run whose results have these URLs, titled "<id> <n>".
func runOf(id string, urls ...string) Run {
	r := Run{Engine: id, Outcome: engine.OK}
	for i, u := range urls {
		r.Results = append(r.Results, engine.Result{URL: u, Title: fmt.Sprintf("%s %d", id, i+1)})
	}
	return r
}

func urls(rs []engine.Result) string {
	var s []string
	for _, r := range rs {
		s = append(s, r.URL)
	}
	return strings.Join(s, " ")
}

func TestMergeScore(t *testing.T) {
	rk := Ranking{Weights: map[string]float64{"duckduckgo": 0.5}, Order: []string{"brave", "bing", "duckduckgo", "mojeek"}}
	runs := []Run{
		runOf("bing", "https://a.example/", "https://b.example/", "https://c.example/"),
		runOf("brave", "https://b.example/", "https://d.example/"),
		runOf("duckduckgo", "https://a.example/", "https://c.example/"),
	}
	got := Merge(runs, rk)
	// a: 1/1 + 0.5/1 = 1.5    b: 1/2 + 1/1 = 1.5    d: 1/2 = 0.5
	// c: 1/3 + 0.5/2 = 0.583
	// a and b tie at 1.5: b's lead is brave (1/1), a's is bing (1/1),
	// and brave comes first in Order.
	if want := "https://b.example/ https://a.example/ https://c.example/ https://d.example/"; urls(got) != want {
		t.Fatalf("order:\n got  %s\n want %s", urls(got), want)
	}
	for i, want := range []float64{1.5, 1.5, 1.0/3 + 0.25, 0.5} {
		if math.Abs(got[i].Score-want) > 1e-9 {
			t.Errorf("%s: score %v, want %v", got[i].URL, got[i].Score, want)
		}
	}
	if b := got[0]; b.Title != "brave 1" || fmt.Sprint(b.Hits) != "[{bing 2} {brave 1}]" {
		t.Errorf("b: title %q, hits %v", b.Title, b.Hits)
	}
	if c := got[2]; c.Title != "bing 3" {
		t.Errorf("c: lead should be bing (1/3 > 0.5/2), title %q", c.Title)
	}
}

func TestMergeDedupe(t *testing.T) {
	runs := []Run{
		runOf("bing", "http://www.example.org/rust/?utm_source=bing", "https://other.example/"),
		runOf("brave", "https://example.org/rust?ref=brave&fbclid=1#top"),
		runOf("mojeek", "javascript:alert(1)", "", "/relative", "https://EXAMPLE.org/rust"),
	}
	got := Merge(runs, Ranking{Order: []string{"brave", "bing", "mojeek"}})
	if len(got) != 3 {
		t.Fatalf("%d results: %s", len(got), urls(got))
	}
	// example.org/rust?ref=brave and example.org/rust differ; Bing's and
	// Mojeek's are one page, which scores 1/1 + 1/4 and comes first.
	// Brave's link loses fbclid and keeps its fragment.
	if want := "http://www.example.org/rust/ https://example.org/rust?ref=brave#top https://other.example/"; urls(got) != want {
		t.Errorf("got  %s\nwant %s", urls(got), want)
	}
	if h := fmt.Sprint(got[0].Hits); h != "[{bing 1} {mojeek 4}]" || got[0].Score != 1.25 {
		t.Errorf("hits %s", h)
	}
}

func TestMergeEngineCountsOnce(t *testing.T) {
	runs := []Run{runOf("bing", "https://a.example/x", "https://b.example/", "http://a.example/x/")}
	got := Merge(runs, Ranking{})
	if len(got) != 2 || got[0].Score != 1 || len(got[0].Hits) != 1 {
		t.Errorf("%+v", got)
	}
}

func TestMergeTiesAndUnknownEngines(t *testing.T) {
	// Equal shares: the link and title come from the engine earlier in
	// Order. Engines not in Order come after, in the runs' order.
	runs := []Run{
		runOf("zeta", "https://a.example/?from=zeta"),
		runOf("mojeek", "https://a.example/?from=mojeek", "https://b.example/"),
		runOf("bing", "https://c.example/", "https://a.example/?from=bing"),
	}
	rk := Ranking{Weights: map[string]float64{"zeta": 2}, Order: []string{"bing", "mojeek"}}
	got := Merge(runs, rk)
	// a?from=… are three different pages. zeta's a: 2/1 = 2, mojeek's a: 1,
	// bing's c: 1, bing's a: 0.5, mojeek's b: 0.5.
	want := "https://a.example/?from=zeta https://c.example/ https://a.example/?from=mojeek https://a.example/?from=bing https://b.example/"
	if urls(got) != want {
		t.Errorf("got  %s\nwant %s", urls(got), want)
	}
	// Same page from two engines with equal shares.
	got = Merge([]Run{runOf("mojeek", "https://x.example/m"), runOf("bing", "https://x.example/m/")}, Ranking{Order: []string{"bing", "mojeek"}})
	if len(got) != 1 || got[0].URL != "https://x.example/m/" || got[0].Title != "bing 1" {
		t.Errorf("%+v", got)
	}
}

func TestMergeEmpty(t *testing.T) {
	if got := Merge(nil, Ranking{}); len(got) != 0 {
		t.Errorf("%+v", got)
	}
	if got := Merge([]Run{{Engine: "bing", Outcome: engine.Timeout}}, Ranking{}); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// imageRun builds a run of image results, one per [page, image] pair.
func imageRun(id string, pairs ...[2]string) Run {
	r := Run{Engine: id, Outcome: engine.OK}
	for i, p := range pairs {
		r.Results = append(r.Results, engine.Result{
			URL: p[0], SourceURL: p[0], ImageURL: p[1], ThumbnailURL: p[1] + "?thumb",
			Title: fmt.Sprintf("%s %d", id, i+1),
		})
	}
	return r
}

// Image results are deduped on the image's address: three pictures on one
// page stay three results, and one picture that two engines found is one,
// even when they name different pages for it.
func TestMergeDedupesImagesOnTheImage(t *testing.T) {
	page := "https://zoo.example/red-panda"
	runs := []Run{
		imageRun("bing",
			[2]string{page, "https://cdn.zoo.example/a.jpg"},
			[2]string{page, "https://cdn.zoo.example/b.jpg"},
			[2]string{page, "https://cdn.zoo.example/c.jpg"},
			[2]string{"https://blog.example/post", "https://img.example/shared.jpg"}),
		imageRun("brave",
			[2]string{"https://other.example/copy", "https://img.example/shared.jpg?utm_source=x"},
			[2]string{page, "https://cdn.zoo.example/d.jpg"}),
		// A result without a usable image address is dropped.
		imageRun("mojeek", [2]string{page, "javascript:alert(1)"}),
	}
	got := Merge(runs, Ranking{Order: []string{"brave", "bing"}})
	if len(got) != 5 {
		t.Fatalf("got %d results, want 5: %+v", len(got), got)
	}
	byImage := map[string]engine.Result{}
	for _, r := range got {
		byImage[r.ImageURL] = r
	}
	for _, img := range []string{"a", "b", "c", "d"} {
		r, ok := byImage["https://cdn.zoo.example/"+img+".jpg"]
		if !ok || r.URL != page {
			t.Errorf("image %s: %+v", img, r)
		}
	}
	var shared engine.Result
	for _, r := range got {
		if strings.HasPrefix(r.ImageURL, "https://img.example/shared.jpg") {
			shared = r
		}
	}
	if e := shared.Engines(); len(e) != 2 {
		t.Errorf("the shared image: engines %v, want both", e)
	}
	// Brave leads it (position 1 against Bing's 4), so its page, image
	// and thumbnail are the ones shown, as they were given.
	if shared.URL != "https://other.example/copy" || shared.ImageURL != "https://img.example/shared.jpg?utm_source=x" ||
		shared.ThumbnailURL != shared.ImageURL+"?thumb" {
		t.Errorf("the shared image: %+v", shared)
	}

	// A web result and an image result with one address are not merged.
	mixed := Merge([]Run{
		runOf("bing", "https://cdn.zoo.example/a.jpg"),
		imageRun("brave", [2]string{page, "https://cdn.zoo.example/a.jpg"}),
	}, Ranking{})
	if len(mixed) != 2 {
		t.Errorf("web and image result with one address: %d results", len(mixed))
	}
}
