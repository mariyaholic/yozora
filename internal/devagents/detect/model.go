//go:build yozoradev

package detect

import (
	"regexp"
	"strings"
)

var (
	claudeModel = regexp.MustCompile(`^claude-(?:(opus|sonnet|haiku|fable)-(\d+)(?:-(\d{1,2}))?|(\d+)(?:-(\d{1,2}))?-(opus|sonnet|haiku|fable))(?:-\d{8})?(?:\[.*\])?$`)
	gptModel    = regexp.MustCompile(`^gpt-([\d.]+)(?:-(.+))?$`)
)

// ModelName turns a model id into the short name people use: "claude-opus-5-5"
// becomes "Opus 5.5", "gpt-5.1-codex" becomes "GPT-5.1 Codex". Ids it does not
// recognise come back unchanged.
func ModelName(id string) string {
	id = strings.TrimSpace(id)
	low := strings.ToLower(id)
	if m := claudeModel.FindStringSubmatch(low); m != nil {
		family, major, minor := m[1], m[2], m[3]
		if family == "" {
			family, major, minor = m[6], m[4], m[5]
		}
		name := strings.ToUpper(family[:1]) + family[1:] + " " + major
		if minor != "" {
			name += "." + minor
		}
		return name
	}
	if m := gptModel.FindStringSubmatch(low); m != nil {
		name := "GPT-" + m[1]
		for _, part := range strings.Split(m[2], "-") {
			if part != "" {
				name += " " + strings.ToUpper(part[:1]) + part[1:]
			}
		}
		return name
	}
	return id
}
