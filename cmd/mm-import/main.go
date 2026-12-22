// Command mm-import moves the data of minime from JSON files into the
// SQLite database. Its argument is the data directory.
package main

import (
	"context"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: mm-import DIR")
		os.Exit(2)
	}
	result, err := importStore(context.Background(), os.Args[1], lockTimeout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mm-import:", err)
		os.Exit(1)
	}
	fmt.Printf("Imported %d tickets and %d sessions.\n", result.tickets, result.sessions)
}
