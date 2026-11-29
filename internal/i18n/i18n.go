// SPDX-License-Identifier: AGPL-3.0-or-later

// Package i18n holds the message catalog that every page string goes
// through. v1 ships English only; another language is one more file in
// web/locales.
package i18n

import (
	"fmt"
	"io/fs"
	"sort"

	"github.com/BurntSushi/toml"
)

// Catalog holds the messages of one language, keyed by dotted names such
// as "home.placeholder".
type Catalog struct {
	lang string
	msgs map[string]string
}

// Load reads locales/<lang>.toml from fsys. Tables nest keys, so
//
//	[home]
//	placeholder = "Search the web..."
//
// defines "home.placeholder". Every value must be a string.
func Load(fsys fs.FS, lang string) (*Catalog, error) {
	b, err := fs.ReadFile(fsys, "locales/"+lang+".toml")
	if err != nil {
		return nil, fmt.Errorf("i18n: %w", err)
	}
	var raw map[string]any
	if _, err := toml.Decode(string(b), &raw); err != nil {
		return nil, fmt.Errorf("i18n: %s: %w", lang, err)
	}
	c := &Catalog{lang: lang, msgs: map[string]string{}}
	if err := c.flatten("", raw); err != nil {
		return nil, fmt.Errorf("i18n: %s: %w", lang, err)
	}
	return c, nil
}

func (c *Catalog) flatten(prefix string, m map[string]any) error {
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		switch v := v.(type) {
		case string:
			c.msgs[key] = v
		case map[string]any:
			if err := c.flatten(key, v); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s: value is %T, want a string", key, v)
		}
	}
	return nil
}

// Lang returns the catalog's language tag, for <html lang>.
func (c *Catalog) Lang() string { return c.lang }

// T returns the message for key. With args, the message is a fmt format.
// A missing key is an error, so a template that uses one fails to render
// in tests instead of showing a blank.
func (c *Catalog) T(key string, args ...any) (string, error) {
	msg, ok := c.msgs[key]
	if !ok {
		return "", fmt.Errorf("i18n: %s: no message %q", c.lang, key)
	}
	if len(args) > 0 {
		return fmt.Sprintf(msg, args...), nil
	}
	return msg, nil
}

// Has reports whether key has a message.
func (c *Catalog) Has(key string) bool {
	_, ok := c.msgs[key]
	return ok
}

// Keys returns every key, sorted.
func (c *Catalog) Keys() []string {
	keys := make([]string, 0, len(c.msgs))
	for k := range c.msgs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
