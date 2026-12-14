package main

import (
	"flag"
	"log"

	"circle.local/social/internal/app"
)

func main() {
	seed := flag.Bool("seed", false, "seed idempotent demo content (see SEED_DEMO) and exit without serving")
	flag.Parse()
	if *seed {
		if err := app.SeedDemo(); err != nil {
			log.Fatal(err)
		}
		return // exit 0
	}
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
