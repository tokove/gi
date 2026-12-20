package skills

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func put(t *testing.T, dir, path, contents string) string {
	t.Helper()
	path = filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadAndRead(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw := "\uFEFF---\r\ndescription: >-\r\n  Read <books>\r\n  & notes\r\n---\r\n"
	first := put(t, dir, "books/SKILL.md", raw+"original")
	put(t, dir, "books/nested/SKILL.md", raw)
	put(t, dir, "manual.md", "---\nname: secret\ndescription: private\ndisable-model-invocation: true\n---\nmanual")
	put(t, dir, "notes.md", "plain text")
	put(t, dir, "sub/notes.md", raw)
	put(t, dir, ".gitignore", "ignored/\n")
	for _, path := range []string{"ignored", "node_modules", ".hidden"} {
		put(t, dir, path+"/SKILL.md", raw)
	}
	put(t, dir, "other/SKILL.md", "---\nname: books\ndescription: duplicate\n---\n")
	list, warnings, err := Load(ctx, dir, first)
	if err != nil || len(list) != 2 || len(warnings) != 1 || warnings[0].WinnerPath != first {
		t.Fatal(list, warnings, err)
	}
	if list[0].Name != "books" || list[0].BaseDir != filepath.Dir(first) {
		t.Fatal(list[0])
	}
	prompt := FormatForPrompt(list)
	if !strings.Contains(prompt, "Read &lt;books&gt; &amp; notes") || strings.Contains(prompt, "original") || strings.Contains(prompt, "secret") || FormatForPrompt(list[1:]) != "" {
		t.Fatal(prompt)
	}
	put(t, dir, "books/SKILL.md", raw+"  revised\n")
	for i, want := range []string{"revised", "manual"} {
		if got, err := list[i].Read(ctx); err != nil || got != want {
			t.Fatal(got, err)
		}
	}
}

func TestWarningsAndCancellation(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "bad/SKILL.md", "---\ndescription: [\n---")
	put(t, dir, "empty/SKILL.md", "---\nname: empty\n---")
	put(t, dir, "valid/SKILL.md", "---\nname: Bad--name\ndescription: useful\n---")
	list, warnings, err := Load(context.Background(), dir)
	if err != nil || len(list) != 1 || len(warnings) != 3 {
		t.Fatal(list, warnings, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Load(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := list[0].Read(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSymlinkCycle(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "src/SKILL.md", "---\nname: original\ndescription: useful\n---")
	if err := os.Symlink(dir, filepath.Join(dir, "cycle")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(filepath.Join(dir, "src"), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	list, warnings, err := Load(context.Background(), dir)
	if err != nil || len(list) != 1 || len(warnings) != 0 {
		t.Fatal(list, warnings, err)
	}
}
