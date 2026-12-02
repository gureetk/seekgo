// SPDX-License-Identifier: AGPL-3.0-or-later

package mojeek

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"strings"
	"time"

	"github.com/gureetk/seekgo/internal/engine/internal/browser"
	"github.com/gureetk/seekgo/internal/netx"
)

// The handshake, after _captcha_token in SearXNG's
// searx/engines/mojeek.py: get the challenge, solve it, post the solution
// to the verify URL and keep the TokenCookie it sets.

const verifyURL = base + "/captcha/verify"

// DefaultTokenLife is how long a token is kept when the cookie gives no
// expiry. The handshake also runs again when Mojeek rejects the token.
// MinTokenLife and MaxTokenLife bound cookie-supplied lifetimes.
const (
	DefaultTokenLife = time.Hour
	MinTokenLife     = 5 * time.Minute
	MaxTokenLife     = 24 * time.Hour
)

// VerifyRequest returns the handshake's second request: a multipart POST
// with one part named altcha that holds payload (see VerifyPayload).
func VerifyRequest(payload string) (*netx.Request, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	if err := w.WriteField("altcha", payload); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return &netx.Request{
		Method: http.MethodPost,
		URL:    verifyURL,
		Header: http.Header{
			"Accept":          {"application/json, */*;q=0.8"},
			"Accept-Language": {browser.AcceptLanguage("", "")},
			"Content-Type":    {w.FormDataContentType()},
			"Origin":          {base},
			"Referer":         {base + "/"},
			"Sec-Fetch-Dest":  {"empty"},
			"Sec-Fetch-Mode":  {"cors"},
			"Sec-Fetch-Site":  {"same-origin"},
		},
		Body: body.Bytes(),
	}, nil
}

// Solver is Mojeek's netx.Solver.
type Solver struct {
	// Now is the clock for the token's expiry; nil means time.Now.
	Now func() time.Time
}

var _ netx.Solver = Solver{}

// Challenged reports Mojeek's challenge in place of a results page: the
// ALTCHA widget or a link to /captcha/, on a page without a results list.
func (Solver) Challenged(resp *netx.Response) bool {
	if strings.Contains(resp.URL, "/captcha/") {
		return true
	}
	b := resp.Body
	return !bytes.Contains(b, []byte("results-standard")) &&
		(bytes.Contains(b, []byte("<altcha-widget")) || bytes.Contains(b, []byte(`"/captcha/`)))
}

// Solve runs the whole handshake through c. Every failure wraps
// netx.ErrChallengeFailed.
func (s Solver) Solve(ctx context.Context, c netx.Client) (netx.Token, error) {
	resp, err := c.Do(ctx, ChallengeRequest())
	if err != nil {
		return netx.Token{}, fmt.Errorf("mojeek: challenge: %w: %w", netx.ErrChallengeFailed, err)
	}
	if resp.StatusCode != http.StatusOK {
		return netx.Token{}, challengeError("challenge answered HTTP %d", resp.StatusCode)
	}
	ch, err := ParseChallenge(resp.Body)
	if err != nil {
		return netx.Token{}, err
	}
	start := time.Now()
	sol, err := Solve(ctx, ch)
	if err != nil {
		return netx.Token{}, err
	}
	// The widget reports its solving time; SearXNG sends 100 to 200 ms.
	took := max(int(time.Since(start).Milliseconds()), 100+rand.IntN(101))
	payload, err := VerifyPayload(ch, sol, took)
	if err != nil {
		return netx.Token{}, err
	}
	req, err := VerifyRequest(payload)
	if err != nil {
		return netx.Token{}, challengeError("verify request: %v", err)
	}
	resp, err = c.Do(ctx, req)
	if err != nil {
		return netx.Token{}, fmt.Errorf("mojeek: verify: %w: %w", netx.ErrChallengeFailed, err)
	}
	if resp.StatusCode != http.StatusOK {
		return netx.Token{}, challengeError("verify answered HTTP %d", resp.StatusCode)
	}
	if err := ParseVerify(resp.Body); err != nil {
		return netx.Token{}, err
	}
	return s.token(resp)
}

// token reads the TokenCookie that the verify answer sets.
func (s Solver) token(resp *netx.Response) (netx.Token, error) {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	t := now()
	maxSecs := int(MaxTokenLife / time.Second)
	for i := len(resp.SetCookies) - 1; i >= 0; i-- {
		ck := resp.SetCookies[i]
		if ck.Name != TokenCookie || ck.Value == "" || ck.MaxAge < 0 {
			continue
		}
		life := DefaultTokenLife
		switch {
		case ck.MaxAge > 0:
			// Compare Max-Age against the upper limit in seconds before
			// multiplying so a huge value cannot overflow time.Duration.
			if ck.MaxAge >= maxSecs {
				life = MaxTokenLife
			} else {
				life = max(time.Duration(ck.MaxAge)*time.Second, MinTokenLife)
			}
		case !ck.Expires.IsZero():
			life = min(max(ck.Expires.Sub(t), MinTokenLife), MaxTokenLife)
		}
		return netx.Token{Cookies: map[string]string{TokenCookie: ck.Value}, Expires: t.Add(life)}, nil
	}
	return netx.Token{}, challengeError("verify set no %s cookie", TokenCookie)
}
