// Package skills discovers instructions in trusted Markdown files.
// Discovery never runs commands or registers tools.
package skills

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tokove/gi/agent-core/internal/ignore"
	"gopkg.in/yaml.v3"
)

// Skill holds metadata only. FilePath and BaseDir are absolute.
type Skill struct {
	Name, Description      string
	FilePath, BaseDir      string
	DisableModelInvocation bool
}

// Diagnostic reports a warning or a name collision. WinnerPath identifies
// the earlier definition retained on collision.
type Diagnostic struct {
	Path, Message, WinnerPath string
}

var validName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// Load scans explicit files and directories in order. First definition wins.
// Supply user roots before project roots for Pi's precedence. Directory links
// are followed, so trust the entire tree. Cancellation stops traversal.
func Load(ctx context.Context, paths ...string) ([]Skill, []Diagnostic, error) {
	var list []Skill
	var diagnostics []Diagnostic
	seen := make(map[string]bool)
	names := make(map[string]string)
	warn := func(path, message string) {
		diagnostics = append(diagnostics, Diagnostic{Path: path, Message: message})
	}

	add := func(path string) {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			warn(path, "cannot resolve file")
			return
		}
		if seen[resolved] {
			return
		}
		file, err := os.Open(path)
		if err != nil {
			warn(path, "cannot open file")
			return
		}
		defer file.Close()
		raw, err := header(ctx, bufio.NewReader(file))
		var data map[string]any
		if err != nil || yaml.Unmarshal(raw, &data) != nil {
			if filepath.Base(path) == "SKILL.md" {
				warn(path, "invalid YAML frontmatter")
			}
			return
		}
		desc, _ := data["description"].(string)
		if strings.TrimSpace(desc) == "" {
			if filepath.Base(path) == "SKILL.md" {
				warn(path, "description is required")
			}
			return
		}
		name, _ := data["name"].(string)
		dir := filepath.Dir(path)
		if name == "" {
			name = filepath.Base(dir)
		}
		if !validName.MatchString(name) || len(name) > 64 {
			warn(path, "invalid skill name")
		}
		if utf8.RuneCountInString(desc) > 1024 {
			warn(path, "description exceeds 1024 characters")
		}
		if winner, ok := names[name]; ok {
			diagnostics = append(diagnostics, Diagnostic{Path: path, Message: "duplicate skill name", WinnerPath: winner})
			return
		}
		seen[resolved] = true
		names[name] = path
		list = append(list, Skill{Name: name, Description: desc, FilePath: path, BaseDir: dir, DisableModelInvocation: data["disable-model-invocation"] == true})
	}

	var scan func(string, bool, ignore.Rules)
	scan = func(dir string, root bool, rules ignore.Rules) {
		if ctx.Err() != nil {
			return
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			warn(dir, "cannot resolve directory")
			return
		}
		if seen[resolved] {
			return
		}
		seen[resolved] = true
		defer delete(seen, resolved)
		entries, err := os.ReadDir(dir)
		if err != nil {
			warn(dir, "cannot read directory")
			return
		}
		rules = rules.With(dir, ".gitignore", ".ignore", ".fdignore")
		declared := filepath.Join(dir, "SKILL.md")
		if info, err := os.Stat(declared); err == nil && info.Mode().IsRegular() && !rules.Match(declared, false) {
			add(declared)
			return
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			if strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
				continue
			}
			path := filepath.Join(dir, e.Name())
			info, err := os.Stat(path)
			if err != nil || rules.Match(path, info.IsDir()) {
				continue
			}
			if info.IsDir() {
				scan(path, false, rules)
			} else if root && info.Mode().IsRegular() && strings.HasSuffix(e.Name(), ".md") {
				add(path)
			}
		}
	}

	for _, p := range paths {
		if ctx.Err() != nil {
			break
		}
		path, err := filepath.Abs(p)
		if err != nil {
			warn(p, "cannot resolve path")
			continue
		}
		info, err := os.Stat(path)
		switch {
		case err != nil:
			warn(path, "cannot access skill path")
		case info.IsDir():
			scan(path, true, nil)
		case info.Mode().IsRegular() && strings.HasSuffix(path, ".md"):
			add(path)
		default:
			warn(path, "expected a Markdown file or directory")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	return list, diagnostics, nil
}

func header(ctx context.Context, r *bufio.Reader) ([]byte, error) {
	var raw strings.Builder
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, err := r.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		if n == 0 {
			line = strings.TrimPrefix(line, "\uFEFF")
		}
		if strings.TrimRight(line, "\r\n ") == "---" {
			if n > 0 {
				return []byte(raw.String()), nil
			}
		} else if n == 0 {
			return nil, errors.New("missing frontmatter")
		} else {
			raw.WriteString(line)
		}
		if err == io.EOF {
			return nil, io.ErrUnexpectedEOF
		}
	}
}

// Read opens the current file on demand and returns its Markdown body.
// It is safe to call concurrently. Cancellation is checked between reads.
func (s Skill) Read(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	file, err := os.Open(s.FilePath)
	if err != nil {
		return "", err
	}
	defer file.Close()
	r := bufio.NewReader(file)
	if _, err := header(ctx, r); err != nil {
		return "", err
	}
	var body strings.Builder
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		line, err := r.ReadString('\n')
		body.WriteString(line)
		if err == io.EOF {
			return strings.TrimSpace(body.String()), nil
		}
		if err != nil {
			return "", err
		}
	}
}

// FormatForPrompt lists discoverable skills for agents with a read tool.
// Manual-only skills remain available to the host through Skill.Read.
func FormatForPrompt(list []Skill) string {
	var out strings.Builder
	for _, s := range list {
		if s.DisableModelInvocation {
			continue
		}
		if out.Len() == 0 {
			out.WriteString("\n\nUse the read tool to load a skill when its description matches the task. Resolve relative paths from its directory and use absolute paths in tool calls.\n\n<available_skills>\n")
		}
		fmt.Fprintf(&out, "  <skill>\n    <name>%s</name>\n    <description>%s</description>\n    <location>%s</location>\n  </skill>\n", html.EscapeString(s.Name), html.EscapeString(s.Description), html.EscapeString(s.FilePath))
	}
	if out.Len() > 0 {
		out.WriteString("</available_skills>")
	}
	return out.String()
}
