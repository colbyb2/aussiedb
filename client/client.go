package client

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
)

// Client is a connection to an AussieDB server.
type Client struct {
	conn   net.Conn
	reader *bufio.Reader
	writer *bufio.Writer
}

// Connect creates a new connection to an AussieDB server.
func Connect(address string) (*Client, error) {
	conn, err := net.Dial("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("failed to connect: %w", err)
	}

	return &Client{
		conn:   conn,
		reader: bufio.NewReader(conn),
		writer: bufio.NewWriter(conn),
	}, nil
}

// Close closes the connection to the server.
func (c *Client) Close() error {
	return c.conn.Close()
}

// Ping sends a ping and waits for pong. Useful for health checks.
func (c *Client) Ping() error {
	if _, err := fmt.Fprintf(c.writer, "PING\n"); err != nil {
		return err
	}
	if err := c.writer.Flush(); err != nil {
		return err
	}

	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return err
	}

	if strings.TrimSpace(resp) != "PONG" {
		return fmt.Errorf("unexpected response: %s", resp)
	}
	return nil
}

// Get retrieves a value by key.
// Returns (value, true, nil) if found.
// Returns (nil, false, nil) if not found.
// Returns (nil, false, error) on error.
func (c *Client) Get(key []byte) ([]byte, bool, error) {
	// Send request
	if _, err := fmt.Fprintf(c.writer, "GET %d\n", len(key)); err != nil {
		return nil, false, err
	}
	if _, err := c.writer.Write(key); err != nil {
		return nil, false, err
	}
	if err := c.writer.Flush(); err != nil {
		return nil, false, err
	}

	// Read response
	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return nil, false, err
	}
	resp = strings.TrimSpace(resp)

	parts := strings.SplitN(resp, " ", 2)
	switch parts[0] {
	case "VALUE":
		if len(parts) != 2 {
			return nil, false, fmt.Errorf("malformed VALUE response")
		}
		valLen, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, false, fmt.Errorf("invalid value length: %v", err)
		}
		value := make([]byte, valLen)
		if _, err := io.ReadFull(c.reader, value); err != nil {
			return nil, false, err
		}
		return value, true, nil

	case "NOT_FOUND":
		return nil, false, nil

	case "ERROR":
		msg := ""
		if len(parts) > 1 {
			msg = parts[1]
		}
		return nil, false, fmt.Errorf("server error: %s", msg)

	default:
		return nil, false, fmt.Errorf("unexpected response: %s", resp)
	}
}

// Put stores a key-value pair.
func (c *Client) Put(key, value []byte) error {
	// Send request
	if _, err := fmt.Fprintf(c.writer, "PUT %d %d\n", len(key), len(value)); err != nil {
		return err
	}
	if _, err := c.writer.Write(key); err != nil {
		return err
	}
	if _, err := c.writer.Write(value); err != nil {
		return err
	}
	if err := c.writer.Flush(); err != nil {
		return err
	}

	// Read response
	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return err
	}
	resp = strings.TrimSpace(resp)

	parts := strings.SplitN(resp, " ", 2)
	switch parts[0] {
	case "OK":
		return nil
	case "ERROR":
		msg := ""
		if len(parts) > 1 {
			msg = parts[1]
		}
		return fmt.Errorf("server error: %s", msg)
	default:
		return fmt.Errorf("unexpected response: %s", resp)
	}
}

// Delete removes a key from the database.
// Returns true if the key was deleted, false if it didn't exist.
func (c *Client) Delete(key []byte) (bool, error) {
	// Send request
	if _, err := fmt.Fprintf(c.writer, "DELETE %d\n", len(key)); err != nil {
		return false, err
	}
	if _, err := c.writer.Write(key); err != nil {
		return false, err
	}
	if err := c.writer.Flush(); err != nil {
		return false, err
	}

	// Read response
	resp, err := c.reader.ReadString('\n')
	if err != nil {
		return false, err
	}
	resp = strings.TrimSpace(resp)

	parts := strings.SplitN(resp, " ", 2)
	switch parts[0] {
	case "DELETED":
		return true, nil
	case "NOT_FOUND":
		return false, nil
	case "ERROR":
		msg := ""
		if len(parts) > 1 {
			msg = parts[1]
		}
		return false, fmt.Errorf("server error: %s", msg)
	default:
		return false, fmt.Errorf("unexpected response: %s", resp)
	}
}