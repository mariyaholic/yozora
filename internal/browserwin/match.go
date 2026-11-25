//go:build windows

package browserwin

import (
	"errors"
	"regexp"
	"strings"
)

var (
	// ErrUIABusy indicates another UIA call is already running.
	ErrUIABusy = errors.New("UIA busy")
	// ErrOmniboxFocused indicates the user is currently typing in the address bar.
	ErrOmniboxFocused = errors.New("UIA omnibox focused or unavailable")
)

var notificationPrefix = regexp.MustCompile(`^\(\d{1,3}\+?\) `)
var profileSuffix = regexp.MustCompile(`( - YouTube(?: and \d+ more pages?)?) - .+$`)
var morePages = regexp.MustCompile(` and \d+ more pages?$`)

var browserSuffixes = []struct {
	suffix      string
	edgeProfile bool
}{
	{" - Microsoft\u200b Edge Canary", true},
	{" - Microsoft Edge Canary", true},
	{" - Microsoft\u200b Edge Dev", true},
	{" - Microsoft Edge Dev", true},
	{" - Microsoft\u200b Edge Beta", true},
	{" - Microsoft Edge Beta", true},
	{" - Microsoft\u200b Edge", true},
	{" - Microsoft Edge", true},
	{" - Google Chrome Canary", false},
	{" - Google Chrome Dev", false},
	{" - Google Chrome Beta", false},
	{" - Google Chrome", false},
	{" - Chromium", false},
	{" - Brave", false},
	{" - Opera GX", false},
	{" - Opera", false},
	{" - Vivaldi", false},
	{" - Arc", false},
	{" \u2014 Mozilla Firefox Private Browsing", false},
	{" - Mozilla Firefox Private Browsing", false},
	{" \u2014 Mozilla Firefox", false},
	{" - Mozilla Firefox", false},
}

// StripBrowserDecoration removes browser, profile and page-count suffixes.
func StripBrowserDecoration(title string) string {
	for _, b := range browserSuffixes {
		if strings.HasSuffix(title, b.suffix) {
			title = strings.TrimSuffix(title, b.suffix)
			// Edge may append a profile after the tab's YouTube suffix.
			if b.edgeProfile {
				title = profileSuffix.ReplaceAllString(title, "${1}")
			}
			break
		}
	}
	title = morePages.ReplaceAllString(title, "")
	return notificationPrefix.ReplaceAllString(title, "")
}

// MatchYouTubeTitle counts exact matches; index is valid only when count is one.
func MatchYouTubeTitle(titles []string, smtcTitle string) (index int, count int) {
	index = -1
	if smtcTitle == "" {
		return
	}
	for i, title := range titles {
		if StripBrowserDecoration(title) == smtcTitle+" - YouTube" {
			index = i
			count++
		}
	}
	if count != 1 {
		index = -1
	}
	return
}
