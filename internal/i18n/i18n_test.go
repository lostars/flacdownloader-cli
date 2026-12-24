package i18n

import (
	"errors"
	"testing"
)

func TestParseLocale(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		lcAll, lcMessages, lang, listEnv string
		want                             Lang
	}{
		{"empty defaults to EN", "", "", "", "", EN},
		{"english LANG", "", "", "en_US.UTF-8", "", EN},
		{"chinese LANG", "", "", "zh_CN.UTF-8", "", ZH},
		{"chinese traditional dash", "", "", "zh-TW", "", ZH},
		{"chinese bare", "", "", "zh", "", ZH},
		{"LC_ALL overrides LANG", "C.UTF-8", "", "zh_CN.UTF-8", "", EN},
		{"LC_ALL chinese overrides english", "zh_HK.UTF-8", "", "en_US.UTF-8", "", ZH},
		{"LC_MESSAGES overrides LANG", "", "zh_CN.UTF-8", "en_US.UTF-8", "", ZH},
		{"LANGUAGE list first wins zh", "", "", "", "zh_CN:en_US", ZH},
		{"LANGUAGE list first wins en", "", "", "", "en_US:zh_CN", EN},
		{"LANGUAGE overrides non-POSIX LANG", "", "", "en_US.UTF-8", "zh_CN:en_US", ZH},
		{"LANGUAGE overrides non-POSIX LC_MESSAGES", "", "en_US.UTF-8", "en_US.UTF-8", "zh_CN", ZH},
		{"LC_ALL C ignores LANGUAGE", "C", "", "zh_CN.UTF-8", "zh_CN", EN},
		{"LC_ALL C.UTF-8 ignores LANGUAGE", "C.UTF-8", "", "zh_CN.UTF-8", "zh_CN", EN},
		{"POSIX ignores LANGUAGE", "POSIX", "", "zh_CN.UTF-8", "zh_CN", EN},
		{"other language defaults to EN", "", "", "ja_JP.UTF-8", "", EN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseLocale(tc.lcAll, tc.lcMessages, tc.lang, tc.listEnv); got != tc.want {
				t.Fatalf("ParseLocale() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDetectEnvAndDynamicSentinelError(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Set(prev) })

	t.Setenv("LC_ALL", "")
	t.Setenv("LC_MESSAGES", "")
	t.Setenv("LANG", "zh_CN.UTF-8")
	t.Setenv("LANGUAGE", "")
	if got := DetectEnv(); got != ZH {
		t.Fatalf("DetectEnv() = %v, want ZH", got)
	}

	t.Setenv("LANG", "")
	if got := DetectEnv(); got != EN {
		t.Fatalf("DetectEnv() = %v, want EN", got)
	}

	sentinel := Error("english error", "中文错误")
	Set(EN)
	if sentinel.Error() != "english error" {
		t.Fatalf("EN error = %q", sentinel.Error())
	}
	Set(ZH)
	if sentinel.Error() != "中文错误" {
		t.Fatalf("ZH error = %q", sentinel.Error())
	}
	wrapped := Errorf("failed: %w", "失败: %w", sentinel)
	if !errors.Is(wrapped, sentinel) {
		t.Fatal("wrapped localized sentinel lost identity")
	}
}
