package ai

import (
	"fmt"
	"slices"
	"strings"
)

// SystemSection updates a named part of the system prompt. Updates preserve
// the original position. Removing and re-adding a section moves it to the end.
type SystemSection struct {
	Name, Text string
	Remove     bool
}

// GetCurrentSystemMessage replays ordered instructions without modifying history.
// The returned section slice belongs to the caller.
func GetCurrentSystemMessage(messages []Message) SystemMessage {
	var out SystemMessage
	var parts []string
	first := true
	for _, m := range messages {
		system, ok := m.(SystemMessage)
		if !ok {
			continue
		}
		if first {
			out.Timestamp = system.Timestamp
			first = false
		}
		if system.Text != "" {
			parts = append(parts, system.Text)
		}
		for _, section := range system.Sections {
			i := slices.IndexFunc(out.Sections, func(s SystemSection) bool { return s.Name == section.Name })
			switch {
			case section.Remove:
				if i >= 0 {
					out.Sections = slices.Delete(out.Sections, i, i+1)
				}
			case i >= 0:
				out.Sections[i] = section
			default:
				out.Sections = append(out.Sections, section)
			}
		}
	}
	out.Text = strings.Join(parts, "\n\n")
	return out
}

// GetSystemMessageText renders a resolved system message.
func GetSystemMessageText(m SystemMessage) string {
	var parts []string
	if m.Text != "" {
		parts = append(parts, m.Text)
	}
	for _, s := range m.Sections {
		if !s.Remove && s.Text != "" {
			parts = append(parts, s.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// RenderSystemMessageUpdate describes a patch to a model that accepts later instructions.
func RenderSystemMessageUpdate(m SystemMessage) string {
	var parts []string
	if m.Text != "" {
		parts = append(parts, m.Text)
	}
	for _, s := range m.Sections {
		if s.Remove {
			parts = append(parts, fmt.Sprintf("Removed system prompt section \"%s\".", s.Name))
		} else {
			parts = append(parts, fmt.Sprintf("Updated system prompt section \"%s\":\n\n%s", s.Name, s.Text))
		}
	}
	return strings.Join(parts, "\n\n")
}

// ResolveTranscript renders system sections for one request. Models without
// mid-conversation system updates receive a single consolidated prompt.
// The returned context shares unchanged message data with in.
func ResolveTranscript(in Context, supportsUpdates bool) Context {
	if !slices.ContainsFunc(in.Messages, func(m Message) bool { _, ok := m.(SystemMessage); return ok }) {
		return in
	}
	messages := make([]Message, 0, len(in.Messages))
	if !supportsUpdates {
		text := GetSystemMessageText(GetCurrentSystemMessage(in.Messages))
		if text != "" {
			if in.SystemPrompt != "" {
				in.SystemPrompt += "\n\n"
			}
			in.SystemPrompt += text
		}
	}
	for i, msg := range in.Messages {
		system, ok := msg.(SystemMessage)
		if !ok {
			messages = append(messages, msg)
			continue
		}
		if !supportsUpdates {
			continue
		}
		if i == 0 && in.SystemPrompt == "" && len(in.Tools) == 0 {
			system.Text = GetSystemMessageText(system)
		} else {
			system.Text = RenderSystemMessageUpdate(system)
		}
		system.Sections = nil
		if system.Text != "" {
			messages = append(messages, system)
		}
	}
	in.Messages = messages
	return in
}
