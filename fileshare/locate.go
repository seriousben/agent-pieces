package fileshare

import (
	"fmt"
	"path"
	"strings"
)

// UniqueName picks a name nothing else in the directory uses, suffixing -1, -2,
// ... as needed. used is updated in place, so a caller writing several files in
// one pass cannot pick the same name twice. It returns a bare name, so the
// caller joins with its own separator.
func UniqueName(name string, used map[string]bool) string {
	// A leading-dot name has no extension: ".rc" suffixes to ".rc-1", not
	// "-1.rc", so the whole name is the stem.
	ext := ""
	if !strings.HasPrefix(name, ".") {
		ext = path.Ext(name)
	}
	if ext == name {
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	candidate := name
	for n := 1; used[candidate]; n++ {
		candidate = fmt.Sprintf("%s-%d%s", stem, n, ext)
	}
	used[candidate] = true
	return candidate
}
