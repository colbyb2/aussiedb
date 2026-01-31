package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"aussiedb"
)

func main() {
	// Command line flags
	port := flag.Int("port", 7654, "Port to listen on")
	dataDir := flag.String("data", "/data/aussiedb", "Directory for database files")
	flag.Parse()

	// Ensure data directory exists
	if err := os.MkdirAll(*dataDir, 0755); err != nil {
		log.Fatalf("Failed to create data directory: %v", err)
	}

	// Open the database
	dbPath := *dataDir + "/aussie"
	db, err := aussiedb.Open(dbPath)
	if err != nil {
		log.Fatalf("Failed to open database: %v", err)
	}
	log.Printf("Database opened at %s", dbPath)

	// Start TCP server
	listener, err := net.Listen("tcp", fmt.Sprintf(":%d", *port))
	if err != nil {
		log.Fatalf("Failed to listen on port %d: %v", *port, err)
	}
	log.Printf("AussieDB server listening on port %d", *port)

	// Handle graceful shutdown
	shutdown := make(chan os.Signal, 1)
	signal.Notify(shutdown, syscall.SIGINT, syscall.SIGTERM)

	// Track active connections for graceful shutdown
	var wg sync.WaitGroup
	done := make(chan struct{})

	// Accept connections in a goroutine
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				select {
				case <-done:
					return // Server is shutting down
				default:
					log.Printf("Accept error: %v", err)
					continue
				}
			}

			wg.Add(1)
			go func() {
				defer wg.Done()
				handleConnection(conn, db)
			}()
		}
	}()

	// Wait for shutdown signal
	<-shutdown
	log.Println("Shutting down...")

	// Stop accepting new connections
	close(done)
	listener.Close()

	// Wait for active connections to finish (with timeout you could add)
	wg.Wait()

	// Close the database
	if err := db.Close(); err != nil {
		log.Printf("Error closing database: %v", err)
	}

	log.Println("Server stopped")
}

// handleConnection processes commands from a single client connection.
func handleConnection(conn net.Conn, db *aussiedb.DB) {
	defer conn.Close()

	clientAddr := conn.RemoteAddr().String()
	log.Printf("Client connected: %s", clientAddr)
	defer log.Printf("Client disconnected: %s", clientAddr)

	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)

	for {
		// Read request
		req, err := aussiedb.ReadRequest(reader)
		if err != nil {
			if err.Error() != "EOF" {
				log.Printf("[%s] Read error: %v", clientAddr, err)
			}
			return
		}

		// Process request
		var respErr error
		switch req.Command {
		case aussiedb.CmdPing:
			respErr = aussiedb.WritePong(writer)

		case aussiedb.CmdGet:
			value, found, err := db.Get(req.Key)
			if err != nil {
				respErr = aussiedb.WriteError(writer, err.Error())
			} else if !found {
				respErr = aussiedb.WriteNotFound(writer)
			} else {
				respErr = aussiedb.WriteValue(writer, value)
			}

		case aussiedb.CmdPut:
			if err := db.Put(req.Key, req.Value); err != nil {
				respErr = aussiedb.WriteError(writer, err.Error())
			} else {
				respErr = aussiedb.WriteOK(writer)
			}

		case aussiedb.CmdDelete:
			deleted, err := db.Delete(req.Key)
			if err != nil {
				respErr = aussiedb.WriteError(writer, err.Error())
			} else if !deleted {
				respErr = aussiedb.WriteNotFound(writer)
			} else {
				respErr = aussiedb.WriteDeleted(writer)
			}

		default:
			respErr = aussiedb.WriteError(writer, "unknown command")
		}

		// Flush response
		if respErr != nil {
			log.Printf("[%s] Write error: %v", clientAddr, respErr)
			return
		}
		if err := writer.Flush(); err != nil {
			log.Printf("[%s] Flush error: %v", clientAddr, err)
			return
		}
	}
}