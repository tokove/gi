// Command streaming prints visible text from a single DeepSeek response.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/providers/deepseek"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	models := ai.NewModels()
	if err := models.SetProvider(deepseek.New()); err != nil {
		return err
	}
	model, err := models.GetModel("deepseek", "deepseek-flash")
	if err != nil {
		return err
	}

	prompt := strings.Join(os.Args[1:], " ")
	if prompt == "" {
		prompt = "Explain Go interfaces in two sentences."
	}
	input := ai.Context{Messages: []ai.Message{ai.User(prompt)}}
	for event := range models.Stream(ctx, model, input, ai.StreamOptions{}) {
		switch event.Type {
		case ai.EventTextDelta:
			if _, err := fmt.Print(event.Delta); err != nil {
				return err
			}
		case ai.EventDone:
			fmt.Println()
			return nil
		case ai.EventError:
			return event.Err
		}
	}
	return fmt.Errorf("response ended before completion")
}
