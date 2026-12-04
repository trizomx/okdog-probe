package main

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"math/rand/v2"
	"os"
	"time"
)

type updateResult struct {
	RequestVersion uint64 `json:"request_version"`
	Status         string `json:"status"`
	Version        string `json:"version,omitempty"`
}

type storedUpdate struct {
	Binding string       `json:"binding"`
	Result  updateResult `json:"result"`
}

type updateAttempt struct {
	request uint64
	version string
	err     error
}

type managedUpdater struct {
	path          string
	binding       string
	last          *updateResult
	nextAllowed   time.Time
	nextAutomatic time.Time
	running       bool
	results       chan updateAttempt
}

func newManagedUpdater(store *policyStore) *managedUpdater {
	updater := &managedUpdater{
		path:          store.path + ".update",
		binding:       store.binding,
		nextAutomatic: time.Now().Add(time.Duration(rand.IntN(300)) * time.Second),
		results:       make(chan updateAttempt, 1),
	}
	file, err := os.Open(updater.path)
	if err != nil {
		return updater
	}
	defer file.Close()
	result := storedUpdate{}
	err = json.NewDecoder(io.LimitReader(file, maxResponseBytes)).Decode(&result)
	if err == nil && result.Binding == updater.binding {
		updater.last = &result.Result
	}
	return updater
}

// Called on the report loop. Downloading runs in the background so a slow GitHub
// response does not interrupt sampling. The service supervisor starts the new
// binary when the old process exits.
func (updater *managedUpdater) step(ctx context.Context, config configuration) bool {
	now := time.Now()
	select {
	case outcome := <-updater.results:
		updater.running = false
		if outcome.err != nil {
			log.Printf("Agent update: %v", outcome.err)
		}
		status := "up_to_date"
		if outcome.version != "" {
			status = "updated"
		} else if outcome.err != nil {
			status = "failed"
			updater.nextAutomatic = now.Add(15 * time.Minute)
		}
		if outcome.request != 0 {
			last := updateResult{RequestVersion: outcome.request, Status: status, Version: outcome.version}
			if err := writePrivateJSON(updater.path, storedUpdate{Binding: updater.binding, Result: last}); err != nil {
				log.Printf("save Agent update result: %v", err)
			}
			updater.last = &last
		}
		if outcome.version != "" {
			log.Printf("restarting managed Agent with version %s", outcome.version)
			return true
		}
	default:
	}
	if updater.running || now.Before(updater.nextAllowed) {
		return false
	}
	request := config.UpdateRequestVersion
	if updater.last != nil && request <= updater.last.RequestVersion {
		request = 0
	}
	if request == 0 && (!config.AutoUpdate || now.Before(updater.nextAutomatic)) {
		return false
	}
	updater.running = true
	updater.nextAllowed = now.Add(time.Minute)
	updater.nextAutomatic = now.Add(24*time.Hour + time.Duration(rand.IntN(1800))*time.Second)
	go func() {
		version, err := updateAgent(ctx)
		updater.results <- updateAttempt{request: request, version: version, err: err}
	}()
	return false
}
