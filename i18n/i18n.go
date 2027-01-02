package i18n

import (
	"encoding/json"
	"fmt"
	"github.com/CarlSinclair/csuit-libs/authkit"
	"io/fs"
	"net/http"
	"sort"
	"strings"

	"tvt/logger"

	"github.com/CarlSinclair/csuit-libs/accountkit"
	"github.com/CarlSinclair/csuit-libs/auditlog"
	"github.com/CarlSinclair/csuit-libs/authkit/account"
	"github.com/CarlSinclair/csuit-libs/exportkit"
	"github.com/CarlSinclair/csuit-libs/i18nkit"
	"github.com/CarlSinclair/csuit-libs/notifykit"
	"github.com/CarlSinclair/csuit-libs/twofa"
)

// Fallback is the language used when a person's own language is unknown or
// unsupported.
const Fallback = "en"

type Bundle struct {
	langs    map[string]map[string]string
	fallback string
	kit      *i18nkit.Kit
}

func Load(fsys fs.FS, dir, fallback string) (*Bundle, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read locales: %w", err)
	}
	b := &Bundle{langs: map[string]map[string]string{}, fallback: fallback}
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := fs.ReadFile(fsys, dir+"/"+e.Name())
		if err != nil {
			return nil, fmt.Errorf("read locale %s: %w", e.Name(), err)
		}
		flat := map[string]string{}
		if err := json.Unmarshal(data, &flat); err != nil {
			return nil, fmt.Errorf("parse locale %s: %w", e.Name(), err)
		}
		lang := strings.TrimSuffix(e.Name(), ".json")
		for k, v := range sharedStrings(lang) {
			if _, own := flat[k]; !own {
				flat[k] = v
			}
		}
		b.langs[lang] = flat
	}
	if _, ok := b.langs[fallback]; !ok {
		return nil, fmt.Errorf("fallback locale %q not found", fallback)
	}
	b.kit = &i18nkit.Kit{Locales: fsys, Glob: dir + "/*.json", Shared: sharedStrings}
	b.kit.Init()
	return b, nil
}

func (b *Bundle) Has(lang string) bool { _, ok := b.langs[lang]; return ok }

func (b *Bundle) HasKey(lang, key string) bool {
	_, ok := b.langs[lang][key]
	if !ok {
		_, ok = b.langs[b.fallback][key]
	}
	return ok
}

// Langs returns the supported language codes in a stable order.
func (b *Bundle) Langs() []string {
	out := make([]string, 0, len(b.langs))
	for k := range b.langs {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Request is the shared language chain: ?lang=, the signed-in person's saved
// language, Accept-Language, the visitor's country, then English.
func (b *Bundle) Request(r *http.Request, userPref string) string {
	return b.kit.RequestLanguage(r, userPref)
}

// Match picks the supported language for one code or Accept-Language style
// list, English when none fits.
func (b *Bundle) Match(raw string) string { return b.kit.MatchLanguage(raw) }

func (b *Bundle) T(lang, key string, args ...any) string {
	s, ok := b.langs[lang][key]
	if !ok {
		s, ok = b.langs[b.fallback][key]
		if !ok {
			logger.Warn("I18N missing key %q lang=%s", key, lang)
			return key
		}
	}
	if len(args) > 0 {
		return fmt.Sprintf(s, args...)
	}
	return s
}

// Prefix returns every key under prefix (with the prefix stripped) for the
// language, falling back per key, for handing to client-side code.
func (b *Bundle) Prefix(lang, prefix string) map[string]string {
	out := map[string]string{}
	for k, v := range b.langs[b.fallback] {
		if strings.HasPrefix(k, prefix) {
			out[strings.TrimPrefix(k, prefix)] = v
		}
	}
	for k, v := range b.langs[lang] {
		if strings.HasPrefix(k, prefix) {
			out[strings.TrimPrefix(k, prefix)] = v
		}
	}
	return out
}

// TN is T with named {placeholders}, used for stored notifications whose text
// is rendered later in the reader's own language.
func (b *Bundle) TN(lang, key string, vars map[string]string) string {
	s := b.T(lang, key)
	if len(vars) == 0 {
		return s
	}
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		pairs = append(pairs, "{"+k+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

var sharedStrings = i18nkit.MergeShared(twofa.SharedStrings, authkit.StayStrings, auditlog.SharedStrings, accountkit.SharedStrings, exportkit.SharedStrings, account.Strings("TVT", "tvt"), notifykit.SharedStrings)
