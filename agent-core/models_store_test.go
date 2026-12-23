package agent_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/tokove/gi/agent-core"
	"github.com/tokove/gi/ai"
)

func TestFileCatalogStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := agent.NewFileCatalogStore(dir)
	const id = "../vendor/a"
	entry := ai.CatalogEntry{
		CheckedAt: 42,
		ETag:      "etag",
		Models: []ai.Model{{
			ID: "m", Provider: id, API: "api", Input: []string{"text"},
			Headers: http.Header{"X-Api-Key": {"secret"}},
		}},
	}
	if err := store.Write(ctx, id, entry); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	data, err := os.ReadFile(filepath.Join(dir, files[0].Name()))
	if err != nil || bytes.Contains(data, []byte("secret")) || entry.Models[0].Headers == nil {
		t.Fatal("credential leak or input mutation", err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.Write(canceled, id, ai.CatalogEntry{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	ms := ai.NewModels()
	ms.CatalogStore = agent.NewFileCatalogStore(dir)
	got, err := ms.CatalogStore.Read(ctx, id)
	if err != nil || got == nil || got.ETag != "etag" || got.CheckedAt != 42 || got.Models[0].ID != "m" {
		t.Fatal(got, err)
	}
	for range 2 {
		if err := store.Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ms.CatalogStore.Read(ctx, id); err != nil || got != nil {
		t.Fatal(got, err)
	}
}

func TestFileCatalogStoreLegacyJSON(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const providerID = "openai"
	filename := filepath.Join(dir, fmt.Sprintf("%x.json", sha256.Sum256([]byte(providerID))))
	const legacy = `{
		"Models": [{
			"ID": "gpt-test",
			"Provider": "openai",
			"API": "openai-responses",
			"SupportsMidConvoSystemMessages": true,
			"SupportsMidConvoEffort": true
		}],
		"CheckedAt": 1700000000000,
		"ETag": "legacy-etag"
	}`
	if err := os.WriteFile(filename, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	store := agent.NewFileCatalogStore(dir)
	got, err := store.Read(ctx, providerID)
	if err != nil || got == nil || len(got.Models) != 1 {
		t.Fatalf("Read() = (%+v, %v)", got, err)
	}
	if !got.Models[0].SupportsMidConversationSystemMessages || !got.Models[0].SupportsMidConversationEffort {
		t.Fatalf("legacy disk cache compat flags lost: %+v", got.Models[0])
	}
	if err := store.Write(ctx, providerID, *got); err != nil {
		t.Fatal(err)
	}
	persisted, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"SupportsMidConvoSystemMessages":true`, `"SupportsMidConvoEffort":true`} {
		if !bytes.Contains(persisted, []byte(want)) {
			t.Fatalf("missing %s in persisted cache %s", want, persisted)
		}
	}
}

func TestConcurrentCatalogFiles(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			store := agent.NewFileCatalogStore(dir)
			id := fmt.Sprint(i % 3)
			if err := store.Write(ctx, id, ai.CatalogEntry{Source: id}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for i := range 3 {
		id := fmt.Sprint(i)
		value, err := agent.NewFileCatalogStore(dir).Read(ctx, id)
		if err != nil || value == nil || value.Source != id {
			t.Fatal(value, err)
		}
	}
}
