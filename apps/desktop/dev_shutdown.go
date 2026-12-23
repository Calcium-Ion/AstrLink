package main

import (
	"bufio"
	"io"
	"log"
)

// The dev supervisor requests a restart with "quit". EOF also shuts down a
// desktop whose supervisor exited before it could send the request.
func watchDevShutdown(stdin io.Reader, quit func()) {
	lines := bufio.NewScanner(stdin)
	for lines.Scan() {
		if lines.Text() == "quit" {
			quit()
			return
		}
	}
	if err := lines.Err(); err != nil {
		log.Printf("astrlink: reading dev shutdown pipe: %v", err)
		return
	}
	quit()
}
