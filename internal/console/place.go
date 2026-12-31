//go:build linux || darwin

package console

import (
	"path/filepath"
	"strconv"
	"strings"
)

// Folders gives each file a folder of its own: the ID of its kind, and below that what
// tells it from others of its kind, if there are any. With only one kind, that kind's
// files need no folder for it.
func Folders(files []File, oneKind bool) []string {
	out := make([]string, len(files))
	all := make([]int, len(files))
	for i := range files {
		all[i] = i
	}
	tells := []func(File) string{
		func(f File) string { return f.Kind },
		func(f File) string { return strings.Join(f.Testing, "-") },
		func(f File) string { return f.Name },
		func(f File) string { return f.Campaign },
		func(f File) string { return "version-" + strconv.Itoa(f.Version) },
	}
	if oneKind {
		tells = tells[1:]
	}
	var place func(folder string, some []int, tells []func(File) string, always bool)
	place = func(folder string, some []int, tells []func(File) string, always bool) {
		if len(tells) == 0 || len(some) == 1 && !always {
			for _, i := range some {
				out[i] = folder
			}
			return
		}
		groups, order := map[string][]int{}, []string{}
		for _, i := range some {
			key := tells[0](files[i])
			if groups[key] == nil {
				order = append(order, key)
			}
			groups[key] = append(groups[key], i)
		}
		for _, key := range order {
			under := folder
			if len(groups) > 1 || always {
				under = filepath.Join(folder, key)
			}
			place(under, groups[key], tells[1:], false)
		}
	}
	place("", all, tells, !oneKind)
	return out
}
