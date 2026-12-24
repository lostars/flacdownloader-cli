package i18n

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"
)

type Lang uint32

const (
	EN Lang = iota
	ZH
)

var current atomic.Uint32

func init() {
	Set(DetectEnv())
}

// Set switches the active UI and error message language.
func Set(lang Lang) {
	if lang != ZH {
		lang = EN
	}
	current.Store(uint32(lang))
}

// Current returns the active language.
func Current() Lang {
	return Lang(current.Load())
}

// DetectEnv resolves the language following GNU gettext precedence:
// LC_ALL > LC_MESSAGES > LANG determines the base locale; when that base locale
// is not C/POSIX, LANGUAGE (colon-separated preference list) takes precedence.
func DetectEnv() Lang {
	return ParseLocale(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG"), os.Getenv("LANGUAGE"))
}

// ParseLocale inspects locale environment variables using GNU gettext rules and
// returns ZH for Chinese locales, defaulting to EN otherwise.
func ParseLocale(lcAll, lcMessages, lang, language string) Lang {
	base := ""
	for _, value := range []string{lcAll, lcMessages, lang} {
		value = strings.TrimSpace(value)
		if value != "" {
			base = value
			break
		}
	}
	if base != "" && isPOSIXLocale(base) {
		return EN
	}
	for _, entry := range strings.Split(language, ":") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		return matchLocale(entry)
	}
	if base != "" {
		return matchLocale(base)
	}
	return EN
}

func isPOSIXLocale(value string) bool {
	lower := strings.ToLower(strings.TrimSpace(value))
	return lower == "c" || lower == "posix" || strings.HasPrefix(lower, "c.")
}

func matchLocale(value string) Lang {
	if isPOSIXLocale(value) {
		return EN
	}
	lower := strings.ToLower(value)
	if lower == "zh" || strings.HasPrefix(lower, "zh_") || strings.HasPrefix(lower, "zh-") || strings.HasPrefix(lower, "zh.") {
		return ZH
	}
	return EN
}

// T returns the localized string for the current language.
func T(en, zh string) string {
	if Current() == ZH {
		return zh
	}
	return en
}

// Tf formats a localized string for the current language.
func Tf(en, zh string, args ...any) string {
	return fmt.Sprintf(T(en, zh), args...)
}

type localizedError struct {
	en, zh string
}

func (e *localizedError) Error() string {
	return T(e.en, e.zh)
}

// Error returns a distinct error whose message reflects the active language.
func Error(en, zh string) error {
	return &localizedError{en: en, zh: zh}
}

// Errorf formats a localized error using fmt.Errorf (supporting %w wrapping).
func Errorf(en, zh string, args ...any) error {
	return fmt.Errorf(T(en, zh), args...)
}
