package agent_test

import (
	"bytes"
	"context"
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

func TestFileModelsStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	store := agent.NewFileModelsStore(dir)
	const id = "../vendor/a"
	entry := ai.ModelsStoreEntry{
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
	if err := store.Write(canceled, id, ai.ModelsStoreEntry{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	ms := ai.NewModels()
	ms.ModelsStore = agent.NewFileModelsStore(dir)
	got, err := ms.ModelsStore.Read(ctx, id)
	if err != nil || got == nil || got.ETag != "etag" || got.CheckedAt != 42 || got.Models[0].ID != "m" {
		t.Fatal(got, err)
	}
	for range 2 {
		if err := store.Delete(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ms.ModelsStore.Read(ctx, id); err != nil || got != nil {
		t.Fatal(got, err)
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
			store := agent.NewFileModelsStore(dir)
			id := fmt.Sprint(i % 3)
			if err := store.Write(ctx, id, ai.ModelsStoreEntry{Source: id}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for i := range 3 {
		id := fmt.Sprint(i)
		value, err := agent.NewFileModelsStore(dir).Read(ctx, id)
		if err != nil || value == nil || value.Source != id {
			t.Fatal(value, err)
		}
	}
}
