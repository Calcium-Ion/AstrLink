package main

import (
	"io"
	"testing"
	"time"
)

func TestDevShutdownOnQuitOrEOF(t *testing.T) {
	for _, tc := range []struct {
		name, input string
	}{
		{"quit while pipe stays open", "quit\n"},
		{"Windows line ending", "ignore\nquit\r\n"},
		{"supervisor exited", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			done := make(chan int, 1)
			go func() {
				calls := 0
				watchDevShutdown(reader, func() { calls++ })
				done <- calls
			}()
			if tc.input == "" {
				writer.Close()
			} else if _, err := io.WriteString(writer, tc.input); err != nil {
				t.Fatal(err)
			}
			select {
			case calls := <-done:
				if calls != 1 {
					t.Fatalf("quit called %d times", calls)
				}
			case <-time.After(time.Second):
				t.Fatal("supervisor shutdown request ignored")
			}
		})
	}
}
