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

// DetectEnv resolves the language from standard locale environment variables
// (LC_ALL > LC_MESSAGES > LANG > LANGUAGE), defaulting to English.
func DetectEnv() Lang {
	return ParseLocale(os.Getenv("LC_ALL"), os.Getenv("LC_MESSAGES"), os.Getenv("LANG"), os.Getenv("LANGUAGE"))
}

// ParseLocale inspects ordered locale candidates and returns ZH for Chinese
// locales, defaulting to EN otherwise.
func ParseLocale(lcAll, lcMessages, lang, language string) Lang {
	for _, value := range []string{lcAll, lcMessages, lang} {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		return matchLocale(value)
	}
	for _, entry := range strings.Split(language, ":") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		return matchLocale(entry)
	}
	return EN
}

func matchLocale(value string) Lang {
	lower := strings.ToLower(value)
	if lower == "c" || lower == "posix" || strings.HasPrefix(lower, "c.") {
		return EN
	}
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
