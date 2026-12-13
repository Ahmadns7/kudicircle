package main

import (
	"log"

	"circle.local/social/internal/app"
)

func main() {
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
