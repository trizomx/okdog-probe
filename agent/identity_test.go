package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewAgentUUIDUsesMillisecondAndRandomSuffix(t *testing.T) {
	at := time.UnixMilli(1_767_000_123_456)
	prefix := fmt.Sprintf("%012x", at.UnixMilli())
	seen := make(map[string]bool)
	for i := 0; i < 100; i++ {
		uuid := newAgentUUID(at)
		if !uuidPattern.MatchString(uuid) || uuid[14] != '7' || !strings.ContainsRune("89ab", rune(uuid[19])) {
			t.Fatalf("invalid UUIDv7: %s", uuid)
		}
		if uuid[:8]+uuid[9:13] != prefix {
			t.Fatalf("UUID timestamp does not match: %s", uuid)
		}
		if seen[uuid] {
			t.Fatalf("duplicate UUID in a single millisecond: %s", uuid)
		}
		seen[uuid] = true
	}
}

func TestAgentUUIDReinstallRetainsIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "uuid")
	requested := newAgentUUID(time.Now())
	saved, err := loadAgentUUID(path, strings.ToUpper(requested))
	if err != nil || saved != requested {
		t.Fatalf("initial identity = %s, %v", saved, err)
	}
	if saved, err = loadAgentUUID(path, requested); err != nil || saved != requested {
		t.Fatalf("reinstalled identity = %s, %v", saved, err)
	}
	if _, err := loadAgentUUID(path, newAgentUUID(time.Now())); err == nil {
		t.Fatal("reinstall accepted a different UUID")
	}
	if saved, err = loadAgentUUID(path, ""); err != nil || saved != requested {
		t.Fatalf("identity after failed reinstall = %s, %v", saved, err)
	}
}

func TestAgentUUIDConcurrentFirstRunKeepsOneIdentity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "uuid")
	type result struct {
		uuid string
		err  error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			uuid, err := loadAgentUUID(path, "")
			results <- result{uuid, err}
		}()
	}
	first, second := <-results, <-results
	if first.err != nil || second.err != nil || first.uuid != second.uuid {
		t.Fatalf("first run selected different identities: %+v %+v", first, second)
	}
}
