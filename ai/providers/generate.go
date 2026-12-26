//go:build ignore

// Run from ai/providers with go run generate.go /path/to/pi-ai-1.10.0.tgz.
// Only JSON data is read. The npm package is never installed or executed.
package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path"
	"slices"
	"strings"
)

const checksum = "f420440083d4019e957ebaa8cad67d81873c666232f088b9bc4dd4ae558d7c11"

func main() {
	if len(os.Args) != 2 {
		log.Fatal("expected path to pi-ai-1.10.0.tgz")
	}
	f, err := os.Open(os.Args[1])
	check(err)
	defer f.Close()
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	check(err)
	if fmt.Sprintf("%x", sum.Sum(nil)) != checksum {
		log.Fatal("unexpected archive checksum")
	}
	_, err = f.Seek(0, io.SeekStart)
	check(err)
	gz, err := gzip.NewReader(f)
	check(err)
	defer gz.Close()
	archive := tar.NewReader(gz)
	wanted := map[string][]string{
		"typesafe":              {"typesafe-system-one"},
		"cloudflare-workers-ai": {"cloudflare-workers-ai-system-one"},
		"radius":                {"pi-messages", "pi-image", "pi-decision"},
		"google-ai-ultra":       {"google-interactions"},
		"amazon-bedrock":        {"bedrock-converse-stream"},
		"azure":                 {"azure-openai-responses", "openai-completions"},
		"openai-codex":          {"openai-codex-responses"},
		"google-vertex":         {"google-vertex"},
		"cerebras":              {"openai-completions"},
		"huggingface":           {"openai-completions"},
		"meta":                  {"openai-responses"},
		"minimax":               {"anthropic-messages"},
		"nvidia":                {"openai-completions"},
		"together":              {"openai-completions"},
		"zai":                   {"openai-completions"},
		"mistral":               {"mistral-conversations"},
		"openai":                {"openai-responses", "openai-decisions"},
		"anthropic":             {"anthropic-messages"},
		"google":                {"google-generative-ai"},
		"xai":                   {"openai-responses"},
		"groq":                  {"openai-completions"},
		"openrouter":            {"anthropic-messages", "openai-completions", "openrouter-images", "openrouter-chat-images", "typesafe-system-one"},
	}
	for {
		h, err := archive.Next()
		if err == io.EOF {
			break
		}
		check(err)
		name := strings.TrimSuffix(path.Base(h.Name), ".json")
		apis, ok := wanted[name]
		if !ok || h.Name != "package/dist/providers/data/"+name+".json" {
			continue
		}
		var data map[string]map[string]map[string]any
		check(json.NewDecoder(archive).Decode(&data))
		var rows, other []string
		for _, api := range apis {
			if len(data[api]) == 0 {
				log.Fatal("missing API ", api)
			}
			for _, m := range data[api] {
				kind := m["type"]
				if (kind != "chat" && kind != "image" && kind != "classifier") || m["api"] != api || m["provider"] != name {
					log.Fatal("unexpected model in ", name)
				}
				if kind == "chat" {
					delete(m, "type")
				}
				delete(m, "baseUrl")
				delete(m, "inputLimits")
				if compat, ok := m["compat"].(map[string]any); ok {
					for k := range compat {
						switch k {
						case "forceAdaptiveThinking", "supportsTemperature", "supportsLongCacheRetention", "supportsReasoningEffort":
						default:
							delete(compat, k)
						}
					}
					if len(compat) == 0 {
						delete(m, "compat")
					}
				}
				raw, err := json.Marshal(m)
				check(err)
				if kind == "chat" {
					rows = append(rows, string(raw))
				} else {
					other = append(other, string(raw))
				}
			}
		}
		slices.Sort(rows)
		slices.Sort(other)
		rows = append(rows, other...)
		write(strings.ReplaceAll(name, "-", ""), rows)
		delete(wanted, name)
	}
	if len(wanted) != 0 {
		log.Fatal("missing providers")
	}
}

func write(name string, rows []string) {
	f, err := os.Create(path.Join(name, "models.json"))
	check(err)
	out := bufio.NewWriter(f)
	fmt.Fprintln(out, "[")
	fmt.Fprintln(out, "\t"+strings.Join(rows, ",\n\t"))
	fmt.Fprintln(out, "]")
	check(out.Flush())
	check(f.Close())
	fmt.Println(name, len(rows))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
