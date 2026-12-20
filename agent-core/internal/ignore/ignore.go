// Package ignore matches directory-local exclusions for file searches and skills.
package ignore

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

type rule struct {
	dir, pattern          string
	negate, dirOnly, base bool
}

type Rules []rule

// With extends the parent's rules for a subtree, in increasing precedence.
func (rules Rules) With(dir string, names ...string) Rules {
	rules = rules[:len(rules):len(rules)]
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimRight(line, "\r ")
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			line, negate := strings.CutPrefix(line, "!")
			line, dirOnly := strings.CutSuffix(line, "/")
			rules = append(rules, rule{dir, strings.TrimPrefix(line, "/"), negate, dirOnly, !strings.Contains(line, "/")})
		}
	}
	return rules
}

// Match expects a path inside the subtree. Do not descend into ignored directories.
func (rules Rules) Match(path string, isDir bool) bool {
	for i := len(rules) - 1; i >= 0; i-- {
		r := rules[i]
		if r.dirOnly && !isDir {
			continue
		}
		target := filepath.Base(path)
		if !r.base {
			rel, err := filepath.Rel(r.dir, path)
			if err != nil {
				continue
			}
			target = filepath.ToSlash(rel)
		}
		if ok, _ := doublestar.Match(r.pattern, target); ok {
			return !r.negate
		}
	}
	return false
}
