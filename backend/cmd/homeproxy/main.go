package main

import (
	"fmt"
	"log"
	"os"

	"homeproxy/internal/store"
)

func main() {
	dbPath := os.Getenv("HOMEPROXY_DB_PATH")
	if dbPath == "" {
		dbPath = "homeproxy.db"
	}

	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	fmt.Println("homeproxy backend skeleton initialized")
}
