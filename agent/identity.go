package main

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func newUUID() string {
	var id [16]byte
	rand.Read(id[:])
	return formatUUID(id, 4)
}

func newAgentUUID(now time.Time) string {
	var id [16]byte
	rand.Read(id[:])
	milliseconds := uint64(now.UnixMilli())
	for i := 5; i >= 0; i-- {
		id[i] = byte(milliseconds)
		milliseconds >>= 8
	}
	return formatUUID(id, 7)
}

func formatUUID(id [16]byte, version byte) string {
	id[6] = id[6]&0x0f | version<<4
	id[8] = id[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}

func agentUUIDPath(path string) (string, error) {
	if path != "" {
		return filepath.Abs(path)
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find Agent configuration directory: %w", err)
	}
	return filepath.Join(dir, "okdog-agent", "uuid"), nil
}

func loadAgentUUID(path, requested string) (string, error) {
	if requested != "" && !uuidPattern.MatchString(requested) {
		return "", fmt.Errorf("invalid requested Agent UUID")
	}
	requested = strings.ToLower(requested)
	id, err := matchAgentUUID(path, requested)
	if !os.IsNotExist(err) {
		return id, err
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	draft, err := os.CreateTemp(dir, ".agent-uuid-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(draft.Name())

	id = requested
	if id == "" {
		id = newAgentUUID(time.Now())
	}
	_, writeErr := fmt.Fprintln(draft, id)
	if writeErr == nil {
		writeErr = draft.Sync()
	}
	closeErr := draft.Close()
	if writeErr != nil {
		return "", writeErr
	}
	if closeErr != nil {
		return "", closeErr
	}
	// Publish only a complete file. If two starts race, both use the winning UUID.
	if err := os.Link(draft.Name(), path); err != nil {
		if os.IsExist(err) {
			return matchAgentUUID(path, requested)
		}
		return "", err
	}
	return id, nil
}

func matchAgentUUID(path, requested string) (string, error) {
	id, err := readAgentUUID(path)
	if err == nil && requested != "" && id != requested {
		return "", fmt.Errorf("Agent UUID file already uses %s; use that node's installation command", id)
	}
	return id, err
}

func readAgentUUID(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if !uuidPattern.MatchString(id) {
		return "", fmt.Errorf("invalid Agent UUID in %s", path)
	}
	return strings.ToLower(id), nil
}
