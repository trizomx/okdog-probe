package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestUpdaterProtectsInstalledAgent(t *testing.T) {
	for _, name := range []string{"bad checksum", "bad executable", "already current"} {
		t.Run(name, func(t *testing.T) {
			commit := strings.Repeat("a", 40)
			asset := "okdog-agent-linux-" + runtime.GOARCH
			const downloaded = "not an Agent executable"
			const previous = "currently installed Agent"
			current := "0.1.3"
			if name == "already current" {
				current = "0.1.10"
			}
			hash := sha256.Sum256([]byte(downloaded))
			if name == "bad checksum" {
				hash[0] ^= 1
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/releases":
					fmt.Fprint(w, `[{"tag_name":"agent-v0.1.2"},{"tag_name":"agent-v0.1.9"},{"tag_name":"agent-v0.1.10"},
					{"tag_name":"v9.0.0"},{"tag_name":"agent-v9.0.1","prerelease":true},{"tag_name":"agent-v9.0.2","draft":true}]`)
				case "/git/ref/tags/agent-v0.1.10":
					if name == "already current" {
						t.Error("unexpected same-version download")
					}
					fmt.Fprintf(w, `{"object":{"type":"commit","sha":"%s"}}`, commit)
				case "/" + commit + "/downloads/SHA256SUMS":
					fmt.Fprintf(w, "%x  %s\n", hash, asset)
				case "/" + commit + "/downloads/" + asset:
					fmt.Fprint(w, downloaded)
				default:
					t.Errorf("unexpected URL: %s", r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			path := filepath.Join(t.TempDir(), "okdog-agent")
			if err := os.WriteFile(path, []byte(previous), 0700); err != nil {
				t.Fatal(err)
			}
			client := githubUpdateClient{http: server.Client(), api: server.URL, raw: server.URL}
			version, err := client.replace(t.Context(), current, path, 0700)
			if version != "" || (err == nil) != (name == "already current") {
				t.Fatalf("version=%q error=%v", version, err)
			}
			if name == "bad checksum" && !strings.Contains(err.Error(), "checksum") {
				t.Fatalf("expected checksum rejection, got %v", err)
			}
			if name == "bad executable" && !strings.Contains(err.Error(), "Linux binary") {
				t.Fatalf("expected executable rejection, got %v", err)
			}
			result, readErr := os.ReadFile(path)
			if readErr != nil || !bytes.Equal(result, []byte(previous)) {
				t.Fatalf("original executable changed: %v", readErr)
			}
		})
	}
}
