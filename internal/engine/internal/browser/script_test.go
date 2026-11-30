// SPDX-License-Identifier: AGPL-3.0-or-later

package browser

import "testing"

func TestScriptFrom(t *testing.T) {
	const marker = "data: ["
	for _, tc := range []struct {
		name, page, want string
		ok               bool
	}{
		{"in a script", `<p>x</p><script>start({data: [1,2]})</script>`, `data: [1,2]})`, true},
		{"a script with attributes", `<script type="module" nonce="n">a; data: [1]</script>`, `data: [1]`, true},
		{"the first place in the script", `<script>data: [1, "data: [2"]</script>`, `data: [1, "data: [2"]`, true},
		{"the first script that holds it", `<script>var a = 1;</script><script></script><script>data: [1]</script><script>data: [2]</script>`, `data: [1]`, true},
		{"not in the title", `<title>data: [9 - Search</title><script>x({data: [1]})</script>`, `data: [1]})`, true},
		{"not a script tag in the title", `<title><script>data: [9]</script></title><script>data: [1]</script>`, `data: [1]`, true},
		{"not in an attribute", `<input value="data: [9"><a href="?q=data: [9">x</a><script>data: [1]</script>`, `data: [1]`, true},
		{"not a script tag in an attribute", `<input value="<script>data: [9]</script>"><script>data: [1]</script>`, `data: [1]`, true},
		{"not in text", `<p>data: [9]</p><p>&lt;script&gt;data: [8]&lt;/script&gt;</p><script>data: [1]</script>`, `data: [1]`, true},
		{"not in a comment", `<!-- <script>data: [9]</script> --><script>data: [1]</script>`, `data: [1]`, true},
		{"not in a textarea or a style", `<textarea><script>data: [9]</script></textarea><style>data: [8]</style><script>data: [1]</script>`, `data: [1]`, true},
		{"in no script", `<title>data: [9</title><input value="data: [9"><p>data: [9]</p><script>var a;</script>`, ``, false},
		{"in no page", `<html><body>nothing</body></html>`, ``, false},
		{"an empty page", ``, ``, false},
		{"a script that never ends", `<script>data: [1`, `data: [1`, true},
	} {
		got, ok := ScriptFrom([]byte(tc.page), []byte(marker))
		if ok != tc.ok || string(got) != tc.want {
			t.Errorf("%s: got %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
