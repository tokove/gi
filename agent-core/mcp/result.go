package mcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

// ToolDetails keeps structured output and the original identifiers on the host.
type ToolDetails struct {
	Server, Tool      string
	StructuredContent any
}

func convert(server, tool string, resp *sdk.CallToolResult) agent.ToolResult {
	r := agent.ToolResult{
		Details:           ToolDetails{server, tool, resp.StructuredContent},
		StructuredContent: resp.StructuredContent,
		IsError:           resp.IsError,
	}
	var texts []string
	var images []ai.Content
	text := func(s string) {
		texts = append(texts, s)
		r.Content = append(r.Content, ai.TextContent{Text: s})
	}
	image := func(data []byte, mime string) {
		block := ai.ImageContent{MIMEType: mime, Data: base64.StdEncoding.EncodeToString(data)}
		images = append(images, block)
		r.Content = append(r.Content, block)
	}
	for _, block := range resp.Content {
		switch b := block.(type) {
		case *sdk.TextContent:
			text(b.Text)
		case *sdk.ImageContent:
			image(b.Data, b.MIMEType)
		case *sdk.ResourceLink:
			text(fmt.Sprintf("[Resource %s %q]", b.URI, b.Name))
		case *sdk.EmbeddedResource:
			resource := b.Resource
			if resource == nil {
				continue
			}
			mime := strings.ToLower(strings.SplitN(resource.MIMEType, ";", 2)[0])
			switch {
			case resource.Blob == nil:
				text(resource.Text)
			case strings.HasPrefix(mime, "image/"):
				image(resource.Blob, resource.MIMEType)
			case strings.HasPrefix(mime, "text/") || mime == "application/json" || strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml"):
				text(strings.ToValidUTF8(string(resource.Blob), "\uFFFD"))
			}
		}
	}
	if len(resp.Content) == 0 && resp.StructuredContent != nil {
		if data, err := json.Marshal(resp.StructuredContent); err == nil {
			text(string(data))
		}
	}
	combined := strings.Join(texts, "\n")
	if r.IsError && combined == "" {
		text(fmt.Sprintf("MCP tool %s/%s returned an error", server, tool))
	}
	const limit = 20 * 1024
	if len(combined) > limit {
		const marker = "\n[... truncated ...]\n"
		left := (limit - len(marker)) / 2
		right := len(combined) - left
		for !utf8.RuneStart(combined[left]) {
			left--
		}
		for !utf8.RuneStart(combined[right]) {
			right++
		}
		r.Content = append([]ai.Content{ai.TextContent{Text: combined[:left] + marker + combined[right:]}}, images...)
	}
	return r
}
