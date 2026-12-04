package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	updatesAPI          = "https://api.github.com/repos/trizomx/okdog-probe"
	updatesRaw          = "https://raw.githubusercontent.com/trizomx/okdog-probe"
	maxAgentBinaryBytes = 32 * 1024 * 1024
	updatedExitCode     = 42
)

var gitCommitPattern = regexp.MustCompile("^[0-9a-f]{40}$")

type releaseVersion [3]uint32

func parseReleaseVersion(value string) (releaseVersion, bool) {
	var result releaseVersion
	parts := strings.Split(value, ".")
	if len(parts) != len(result) {
		return result, false
	}
	for index, part := range parts {
		number, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(number, 10) != part {
			return result, false
		}
		result[index] = uint32(number)
	}
	return result, true
}

func (version releaseVersion) newerThan(other releaseVersion) bool {
	for index, part := range version {
		if part != other[index] {
			return part > other[index]
		}
	}
	return false
}

type githubUpdateClient struct {
	http *http.Client
	api  string
	raw  string
}

func newGithubUpdateClient() githubUpdateClient {
	return githubUpdateClient{
		api: updatesAPI, raw: updatesRaw,
		http: &http.Client{
			Timeout: 45 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (client githubUpdateClient) get(ctx context.Context, target string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "okdog-agent-updater")
	response, err := client.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("GitHub update HTTP %d", response.StatusCode)
	}
	return response, nil
}

func (client githubUpdateClient) read(ctx context.Context, target string, limit int64) ([]byte, error) {
	response, err := client.get(ctx, target)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("GitHub update metadata is too large")
	}
	return data, nil
}

func (client githubUpdateClient) latest(ctx context.Context, current string) (string, error) {
	version, valid := parseReleaseVersion(current)
	if !valid {
		return "", errors.New("unknown installed Agent version")
	}
	body, err := client.read(ctx, client.api+"/releases?per_page=20", 1024*1024)
	if err != nil {
		return "", err
	}
	var releases []struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(body, &releases); err != nil {
		return "", errors.New("invalid GitHub release list")
	}
	best := ""
	for _, release := range releases {
		if release.Draft || release.Prerelease || !strings.HasPrefix(release.Tag, "agent-v") {
			continue
		}
		next, valid := parseReleaseVersion(strings.TrimPrefix(release.Tag, "agent-v"))
		if valid && next.newerThan(version) {
			best, version = release.Tag, next
		}
	}
	return best, nil
}

func (client githubUpdateClient) pinnedAssetBase(ctx context.Context, tag string) (string, error) {
	body, err := client.read(ctx, client.api+"/git/ref/tags/"+tag, 16*1024)
	if err != nil {
		return "", err
	}
	var ref struct {
		Object struct {
			Type string `json:"type"`
			SHA  string `json:"sha"`
		} `json:"object"`
	}
	if err := json.Unmarshal(body, &ref); err != nil || ref.Object.Type != "commit" || !gitCommitPattern.MatchString(ref.Object.SHA) {
		return "", errors.New("expected a commit-tagged Agent release")
	}
	return client.raw + "/" + ref.Object.SHA + "/downloads", nil
}

func assetChecksum(metadata []byte, asset string) ([]byte, error) {
	var digest []byte
	for _, line := range strings.Split(string(metadata), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[1] != asset {
			continue
		}
		value, err := hex.DecodeString(fields[0])
		if digest != nil || err != nil || len(value) != sha256.Size {
			return nil, errors.New("invalid or repeated Agent checksum")
		}
		digest = value
	}
	if digest == nil {
		return nil, errors.New("Agent checksum is missing")
	}
	return digest, nil
}

func verifyAgentBinary(file *os.File) error {
	binary, err := elf.NewFile(file)
	if err != nil {
		return errors.New("Agent update is not a Linux binary")
	}
	machine := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]
	if machine == elf.EM_NONE || binary.Machine != machine || binary.Class != elf.ELFCLASS64 ||
		binary.Type != elf.ET_EXEC && binary.Type != elf.ET_DYN || binary.Entry == 0 {
		return errors.New("Agent update has the wrong executable format")
	}
	for _, program := range binary.Progs {
		if program.Type == elf.PT_INTERP {
			return errors.New("Agent update requires an external loader")
		}
	}
	return nil
}

// Returning an empty version means the running binary is already current.
func updateAgent(ctx context.Context) (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return "", err
	}
	lock, err := os.OpenFile(path+".update.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return "", errors.New("another Agent update is already in progress")
	}
	candidate, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	running, err := os.Stat("/proc/self/exe")
	if err != nil || !os.SameFile(candidate, running) {
		return "", errors.New("Agent binary already changed on disk; restart the service")
	}
	return newGithubUpdateClient().replace(ctx, agentVersion, path, candidate.Mode().Perm())
}

func (client githubUpdateClient) replace(ctx context.Context, current, path string, mode os.FileMode) (string, error) {
	tag, err := client.latest(ctx, current)
	if err != nil || tag == "" {
		return "", err
	}
	base, err := client.pinnedAssetBase(ctx, tag)
	if err != nil {
		return "", err
	}
	asset := "okdog-agent-linux-" + runtime.GOARCH
	metadata, err := client.read(ctx, base+"/SHA256SUMS", 16*1024)
	if err != nil {
		return "", err
	}
	expected, err := assetChecksum(metadata, asset)
	if err != nil {
		return "", err
	}

	response, err := client.get(ctx, base+"/"+asset)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	parent, err := os.Open(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer parent.Close()
	draft, err := os.CreateTemp(parent.Name(), ".okdog-agent-update-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(draft.Name())
	defer draft.Close()

	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(draft, hash), io.LimitReader(response.Body, maxAgentBinaryBytes+1))
	if err != nil {
		return "", err
	}
	if size == 0 || size > maxAgentBinaryBytes || !bytes.Equal(hash.Sum(nil), expected) {
		return "", errors.New("Agent update checksum or size check failed")
	}
	if err := verifyAgentBinary(draft); err != nil {
		return "", err
	}
	if err := draft.Chmod(mode); err != nil {
		return "", err
	}
	if err := draft.Sync(); err != nil {
		return "", err
	}
	if err := draft.Close(); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Rename(draft.Name(), path); err != nil {
		return "", err
	}
	// Once Rename succeeds the new binary is ready to run, even if this filesystem cannot sync directories.
	if err := parent.Sync(); err != nil {
		return strings.TrimPrefix(tag, "agent-v"), fmt.Errorf("updated Agent, directory sync failed: %w", err)
	}
	return strings.TrimPrefix(tag, "agent-v"), nil
}
