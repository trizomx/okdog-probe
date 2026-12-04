package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	configurationProtocol     = 2
	configurationStoreVersion = 3
	maxConfigurationVersion   = 1<<53 - 1
	maxRemoteIntervalSeconds  = 60
	maxResponseBytes          = 16 * 1024
)

type configuration struct {
	Version               uint64           `json:"version"`
	Metrics               map[string]*bool `json:"metrics"`
	AutoUpdate            bool             `json:"auto_update,omitempty"`
	UpdateRequestVersion  uint64           `json:"update_request_version,omitempty"`
	ReportIntervalSeconds *int             `json:"report_interval_seconds,omitempty"`
}

func (config configuration) enabled(metric string) bool {
	if enabled := config.Metrics[metric]; enabled != nil {
		return *enabled
	}
	switch metric {
	case "cpu", "memory", "disk", "process", "network", "connections":
		return true
	default:
		return false
	}
}

func (config configuration) interval(fallback time.Duration) time.Duration {
	if config.ReportIntervalSeconds == nil {
		return fallback
	}
	return time.Duration(*config.ReportIntervalSeconds) * time.Second
}

func (config configuration) valid() bool {
	if config.Version == 0 || config.Version > maxConfigurationVersion || config.UpdateRequestVersion > config.Version {
		return false
	}
	if seconds := config.ReportIntervalSeconds; seconds != nil && (*seconds < 1 || *seconds > maxRemoteIntervalSeconds) {
		return false
	}
	for metric, enabled := range config.Metrics {
		switch metric {
		case "cpu", "load", "memory", "swap", "disk", "network", "uptime", "gpu", "temperature", "process", "connections":
			if enabled == nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func decodeConfiguration(data []byte) (configuration, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var config configuration
	if err := decoder.Decode(&config); err != nil || !config.valid() {
		return configuration{}, errors.New("invalid collection configuration")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		return configuration{}, errors.New("invalid collection configuration")
	}
	return config, nil
}

type policyStore struct {
	path    string
	binding string
	lock    *os.File
}

type storedConfiguration struct {
	StorageVersion int             `json:"storage_version,omitempty"`
	Binding        string          `json:"binding"`
	Configuration  json.RawMessage `json:"configuration"`
}

func openPolicyStore(uuidPath, endpoint, uuid string) (*policyStore, error) {
	path := uuidPath + ".policy.json"
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("lock Agent configuration: %w", err)
	}
	return &policyStore{
		path: path, lock: lock,
		binding: fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint+"\x00"+uuid))),
	}, nil
}

func (store *policyStore) load() (configuration, error) {
	file, err := os.Open(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return configuration{}, nil
	}
	if err != nil {
		return configuration{}, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxResponseBytes+1))
	if err != nil || len(data) > maxResponseBytes {
		return configuration{}, errors.New("could not read stored collection configuration")
	}
	var saved storedConfiguration
	if err := json.Unmarshal(data, &saved); err != nil {
		return configuration{}, errors.New("invalid stored collection configuration")
	}
	if saved.Binding != store.binding {
		// A local endpoint or UUID change must not carry the old site's policy across.
		return configuration{}, nil
	}
	config, err := decodeConfiguration(saved.Configuration)
	if err == nil && saved.StorageVersion < configurationStoreVersion {
		// Re-fetch the current policy after an upgrade, including fields the old binary could not apply.
		config.Version = 0
	}
	return config, err
}

func (store *policyStore) save(config configuration) error {
	if !config.valid() {
		return errors.New("invalid collection configuration")
	}
	configJSON, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return writePrivateJSON(store.path, storedConfiguration{StorageVersion: configurationStoreVersion, Binding: store.binding, Configuration: configJSON})
}

func writePrivateJSON(path string, value any) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	draft, err := os.CreateTemp(dir.Name(), ".agent-policy-*")
	if err != nil {
		return err
	}
	defer os.Remove(draft.Name())
	writeErr := json.NewEncoder(draft).Encode(value)
	if writeErr == nil {
		writeErr = draft.Sync()
	}
	if closeErr := draft.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		return writeErr
	}
	if err := os.Rename(draft.Name(), path); err != nil {
		return err
	}
	return dir.Sync()
}
