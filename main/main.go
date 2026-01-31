package main

import (
	"aussiedb"
	"fmt"
)

func main() {
	db, err := aussiedb.Open("./mydata")
	if err != nil {
		panic(err)
	}
	defer db.Close()

	db.Put([]byte("name"), []byte("Aussie"))
	db.Put([]byte("type"), []byte("Australian Shepherd"))

    val, found, _ := db.Get([]byte("color"))
    fmt.Printf("color = %s (found: %v)\n", val, found)

    // Explicit transaction
    tx, _ := db.Begin()
    tx.Put([]byte("color"), []byte("merle"))
    tx.Put([]byte("age"), []byte("3"))
    tx.Commit()
}