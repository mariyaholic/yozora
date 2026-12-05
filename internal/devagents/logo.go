//go:build yozoradev

package devagents

import (
	"net/url"
	"regexp"
	"strings"
)

// toolLogos maps a tool name to the site whose icon is its logo. Tools left
// out (Aider has no icon at a usable size) fall back to large_image, or to
// the Discord application's icon.
var toolLogos = map[string]string{
	"Claude Code":  "claude.ai",
	"Claude":       "claude.ai",
	"Codex":        "chatgpt.com",
	"ChatGPT":      "chatgpt.com",
	"Cursor":       "cursor.com",
	"Windsurf":     "windsurf.com",
	"Antigravity":  "antigravity.google",
	"Kiro":         "kiro.dev",
	"Trae":         "trae.ai",
	"opencode":     "opencode.ai",
	"dsh":          "deepseek.com",
	"MiMo Code":    "mimo.xiaomi.com",
	"Hermes":       "nousresearch.com",
	"Command Code": "commandcode.ai",
	"Cline":        "cline.bot",
	"WorkBuddy":    "workbuddy.ai",
	"Gemini CLI":   "geminicli.com",
	"Freebuff":     "freebuff.com",
}

var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// logoURL turns a logo reference into an image URL Discord can fetch: an
// https URL is kept, a site name becomes that site's 128 px icon from Google's
// icon service. This URL answers without a redirect, which Discord's image
// proxy needs; nothing from this machine is in it. Anything else gives "".
func logoURL(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if u, err := url.Parse(ref); err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil {
		return ref
	}
	site := strings.ToLower(ref)
	if !domainPattern.MatchString(site) {
		return ""
	}
	return "https://t0.gstatic.com/faviconV2?client=SOCIAL&type=FAVICON&fallback_opts=TYPE,SIZE,URL&url=https://" + site + "&size=128"
}

// logoFor picks the card image for a tool: the user's logo entry, then the
// built-in table when logos are on, then large_image.
func logoFor(tool string, cfg Config) string {
	for name, ref := range cfg.Logo {
		if strings.EqualFold(strings.TrimSpace(name), tool) {
			if u := logoURL(ref); u != "" {
				return u
			}
		}
	}
	if cfg.Logos {
		if site, ok := toolLogos[tool]; ok {
			return logoURL(site)
		}
	}
	return logoURL(cfg.LargeImage)
}
