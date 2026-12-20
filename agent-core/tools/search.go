package tools

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/agent-core/internal/ignore"
)

const listing = `"path":{"type":"string"},"limit":{"type":"integer","minimum":1,"maximum":2147483647}`
const search = `{"type":"object","required":["pattern"],"properties":{"pattern":{"type":"string"},` + listing

type lines struct {
	strings.Builder
	count     int
	truncated bool
}

func (out *lines) add(line string) bool {
	if out.Len()+len(line)+1 > maxBytes {
		out.truncated = true
		return false
	}
	if out.count > 0 {
		out.WriteByte('\n')
	}
	out.WriteString(line)
	out.count++
	return true
}

func (out *lines) finish(empty string) agent.ToolResult {
	if out.truncated {
		out.WriteString("\n[Output truncated]")
	}
	if out.Len() == 0 {
		return result(empty)
	}
	return result(out.String())
}

// LS lists entries including hidden files, with a trailing slash for directories.
func LS(cwd string) agent.Tool {
	return local("ls", "List directory entries, including hidden files. Default limit 500.", `{"type":"object","properties":{`+listing+`}}`,
		func(ctx context.Context, args map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			entries, err := os.ReadDir(resolve(cwd, args))
			if err != nil {
				return failure("Cannot list directory."), nil
			}
			sort.SliceStable(entries, func(i, j int) bool { return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name()) })
			limit := number(args, "limit", 500)
			var out lines
			for _, entry := range entries {
				if ctx.Err() != nil {
					return agent.ToolResult{}, ctx.Err()
				}
				name := entry.Name()
				if entry.IsDir() {
					name += "/"
				}
				if out.count >= limit || !out.add(name) {
					out.truncated = true
					break
				}
			}
			return out.finish("(empty directory)"), nil
		})
}

// Find searches relative paths with glob patterns. A bare pattern matches basenames.
func Find(cwd string) agent.Tool {
	return local("find", "Find files by glob, e.g. *.go or src/**/*.ts. Default limit 1000.", search+`}}`,
		func(ctx context.Context, args map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			glob := args["pattern"].(string)
			if !doublestar.ValidatePattern(glob) {
				return failure("Invalid glob."), nil
			}
			limit := number(args, "limit", 1000)
			var out lines
			err := walk(ctx, resolve(cwd, args), glob, func(path, rel string) error {
				if out.count >= limit || !out.add(rel) {
					out.truncated = true
					return fs.SkipAll
				}
				return nil
			})
			if err != nil && !errors.Is(err, fs.SkipAll) {
				return failure("Cannot search path."), ctx.Err()
			}
			return out.finish("No files found matching pattern"), ctx.Err()
		})
}

// Grep searches text files with Go regular expressions or literal patterns.
func Grep(cwd string) agent.Tool {
	return local("grep", "Search file contents with a regex or literal string. Use glob to filter files and context for surrounding lines. Default limit 100 matches.", search+`,
		"glob":{"type":"string"},"ignoreCase":{"type":"boolean"},"literal":{"type":"boolean"},
		"context":{"type":"integer","minimum":0,"maximum":2000}}}`,
		func(ctx context.Context, args map[string]any, _ func(agent.ToolResult)) (agent.ToolResult, error) {
			pattern := args["pattern"].(string)
			if args["literal"] == true {
				pattern = regexp.QuoteMeta(pattern)
			}
			if args["ignoreCase"] == true {
				pattern = "(?i)" + pattern
			}
			re, err := regexp.Compile(pattern)
			if err != nil {
				return failure("Invalid regular expression."), nil
			}
			glob, _ := args["glob"].(string)
			if !doublestar.ValidatePattern(glob) {
				return failure("Invalid glob."), nil
			}
			remaining := number(args, "limit", 100)
			around := number(args, "context", 0)
			var out lines
			err = walk(ctx, resolve(cwd, args), glob, func(path, rel string) error {
				file, err := os.Open(path)
				if err != nil {
					return err
				}
				defer file.Close()
				scanner := bufio.NewScanner(file)
				scanner.Buffer(nil, 8<<20)
				var previous []string
				after := 0
				for n := 1; scanner.Scan(); n++ {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					if bytes.IndexByte(scanner.Bytes(), 0) >= 0 {
						return nil
					}
					match := re.Match(scanner.Bytes())
					line := scanner.Text()
					if len(line) > 500 {
						if chars := []rune(line); len(chars) > 500 {
							line = string(chars[:500]) + " [truncated]"
						}
					}
					if match && remaining > 0 {
						for _, s := range previous {
							if !out.add(s) {
								return fs.SkipAll
							}
						}
						previous = nil
						if !out.add(fmt.Sprintf("%s:%d: %s", rel, n, line)) {
							return fs.SkipAll
						}
						remaining--
						after = around
					} else if after > 0 {
						if !out.add(fmt.Sprintf("%s-%d- %s", rel, n, line)) {
							return fs.SkipAll
						}
						after--
					} else if around > 0 {
						previous = append(previous, fmt.Sprintf("%s-%d- %s", rel, n, line))
						if len(previous) > around {
							previous = previous[1:]
						}
					}
					if remaining == 0 && after == 0 {
						out.truncated = true
						return fs.SkipAll
					}
				}
				if remaining == 0 {
					out.truncated = true
					return fs.SkipAll
				}
				return scanner.Err()
			})
			if err != nil && !errors.Is(err, fs.SkipAll) {
				return failure("Cannot search file or directory."), ctx.Err()
			}
			return out.finish("No matches found"), ctx.Err()
		})
}

func walk(ctx context.Context, root, glob string, visit func(path, rel string) error) error {
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		return visit(root, filepath.Base(root))
	}
	if !info.IsDir() {
		return fs.ErrInvalid
	}
	var descend func(string, ignore.Rules) error
	descend = func(dir string, rules ignore.Rules) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		rules = rules.With(dir, ".gitignore", ".ignore", ".fdignore")
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			path := filepath.Join(dir, entry.Name())
			if entry.Name() == ".git" || rules.Match(path, entry.IsDir()) {
				continue
			}
			if entry.IsDir() {
				if err := descend(path, rules); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() {
				continue
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			target := rel
			if !strings.Contains(glob, "/") {
				target = entry.Name()
			}
			if glob == "" || doublestar.MatchUnvalidated(glob, target) {
				if err := visit(path, rel); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return descend(root, nil)
}
