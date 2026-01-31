package aussiedb

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Protocol Definition
// ====================
// AussieDB uses a simple text-based protocol over TCP.
//
// Commands (client → server):
//   PUT <key_len> <val_len>\n<key_bytes><val_bytes>
//   GET <key_len>\n<key_bytes>
//   DELETE <key_len>\n<key_bytes>
//   PING\n
//
// Responses (server → client):
//   OK\n                           - PUT succeeded
//   VALUE <val_len>\n<val_bytes>   - GET found the key
//   NOT_FOUND\n                    - GET/DELETE key doesn't exist
//   DELETED\n                      - DELETE succeeded
//   PONG\n                         - Response to PING
//   ERROR <message>\n              - Something went wrong
//
// We use length-prefixed binary data so keys/values can contain any bytes,
// including newlines and spaces.

// Command types
const (
	CmdPut    = "PUT"
	CmdGet    = "GET"
	CmdDelete = "DELETE"
	CmdPing   = "PING"
)

// Response prefixes
const (
	RespOK       = "OK"
	RespValue    = "VALUE"
	RespNotFound = "NOT_FOUND"
	RespDeleted  = "DELETED"
	RespPong     = "PONG"
	RespError    = "ERROR"
)

// Request represents a parsed client request.
type Request struct {
	Command string
	Key     []byte
	Value   []byte
}

// ReadRequest reads and parses a request from a buffered reader.
func ReadRequest(r *bufio.Reader) (*Request, error) {
	// Read the command line
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)

	parts := strings.Split(line, " ")
	if len(parts) == 0 {
		return nil, fmt.Errorf("empty command")
	}

	cmd := parts[0]

	switch cmd {
	case CmdPing:
		return &Request{Command: CmdPing}, nil

	case CmdGet, CmdDelete:
		if len(parts) != 2 {
			return nil, fmt.Errorf("%s requires key length", cmd)
		}
		keyLen, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid key length: %v", err)
		}

		// Read key bytes
		key := make([]byte, keyLen)
		if _, err := io.ReadFull(r, key); err != nil {
			return nil, fmt.Errorf("failed to read key: %v", err)
		}

		return &Request{Command: cmd, Key: key}, nil

	case CmdPut:
		if len(parts) != 3 {
			return nil, fmt.Errorf("PUT requires key and value lengths")
		}
		keyLen, err := strconv.Atoi(parts[1])
		if err != nil {
			return nil, fmt.Errorf("invalid key length: %v", err)
		}
		valLen, err := strconv.Atoi(parts[2])
		if err != nil {
			return nil, fmt.Errorf("invalid value length: %v", err)
		}

		// Read key bytes
		key := make([]byte, keyLen)
		if _, err := io.ReadFull(r, key); err != nil {
			return nil, fmt.Errorf("failed to read key: %v", err)
		}

		// Read value bytes
		value := make([]byte, valLen)
		if _, err := io.ReadFull(r, value); err != nil {
			return nil, fmt.Errorf("failed to read value: %v", err)
		}

		return &Request{Command: cmd, Key: key, Value: value}, nil

	default:
		return nil, fmt.Errorf("unknown command: %s", cmd)
	}
}

// WriteResponse writes a response to a writer.
func WriteOK(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s\n", RespOK)
	return err
}

func WriteValue(w io.Writer, value []byte) error {
	_, err := fmt.Fprintf(w, "%s %d\n", RespValue, len(value))
	if err != nil {
		return err
	}
	_, err = w.Write(value)
	return err
}

func WriteNotFound(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s\n", RespNotFound)
	return err
}

func WriteDeleted(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s\n", RespDeleted)
	return err
}

func WritePong(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s\n", RespPong)
	return err
}

func WriteError(w io.Writer, msg string) error {
	_, err := fmt.Fprintf(w, "%s %s\n", RespError, msg)
	return err
}