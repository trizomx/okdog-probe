package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

var agentVersion = "0.1.4"

func main() {
	flags := flag.NewFlagSet("okdog-agent", flag.ExitOnError)
	endpoint := flags.String("endpoint", os.Getenv("OKDOG_AGENT_ENDPOINT"), "Full URL of the report endpoint")
	uuidFile := flags.String("uuid-file", os.Getenv("OKDOG_AGENT_UUID_FILE"), "Path to the persistent Agent UUID file")
	uuid := flags.String("uuid", "", "Agent UUID to use on first install or verify against the existing identity")
	interval := flags.Duration("interval", 3*time.Second, "Time between samples")
	localConfigOnly := flags.Bool("disable-remote-config", false, "Use local configuration only")
	managedUpdates := flags.Bool("managed-updates", false, "Enable safe GitHub updates under a service supervisor")
	update := flags.Bool("update", false, "Update this binary from the trusted GitHub release")
	once := flags.Bool("once", false, "Send one sample and exit")
	version := flags.Bool("version", false, "Print the Agent version and exit")

	var mounts []string
	flags.Func("mount", "Mount point to collect (repeatable, defaults to /)", func(path string) error {
		if !filepath.IsAbs(path) {
			return errors.New("mount point must be an absolute path")
		}
		mounts = append(mounts, filepath.Clean(path))
		return nil
	})
	interfaces := make(map[string]bool)
	flags.Func("interface", "Network interface to collect (repeatable, defaults to non-loopback interfaces)", func(name string) error {
		if name == "" {
			return errors.New("interface name cannot be empty")
		}
		interfaces[name] = true
		return nil
	})
	flags.Parse(os.Args[1:])

	if *version {
		fmt.Println(agentVersion)
		return
	}
	if *update {
		target, err := updateAgent(context.Background())
		if target != "" {
			if err != nil {
				log.Print(err)
			}
			fmt.Println("Updated OKDog Agent to " + target)
			os.Exit(updatedExitCode)
		}
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("OKDog Agent is up to date")
		return
	}
	if *interval <= 0 || flags.NArg() != 0 {
		log.Fatal("expected a positive sampling interval and no positional arguments")
	}
	if len(mounts) == 0 {
		mounts = []string{"/"}
	}
	client, err := newReporter(*endpoint, os.Getenv("OKDOG_AGENT_TOKEN"))
	if err != nil {
		log.Fatal(err)
	}
	uuidPath, err := agentUUIDPath(*uuidFile)
	if err != nil {
		log.Fatalf("resolve Agent identity path: %v", err)
	}
	client.agentUUID, err = loadAgentUUID(uuidPath, *uuid)
	if err != nil {
		log.Fatalf("load Agent identity: %v", err)
	}

	var policy *policyStore
	if !*localConfigOnly {
		policy, err = openPolicyStore(uuidPath, client.url, client.agentUUID)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			log.Fatal("another Agent is already using this UUID file")
		}
		if err != nil {
			log.Printf("using local settings because the policy store is unavailable: %v", err)
		} else {
			defer policy.lock.Close()
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	collector := &collector{mounts: mounts, interfaces: interfaces}
	var updater *managedUpdater
	if *managedUpdates && !*once && policy != nil {
		updater = newManagedUpdater(policy)
	}
	if err := run(ctx, collector, client, *interval, *once, policy, updater); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, collector *collector, client *reporter, localInterval time.Duration, once bool, policy *policyStore, updater *managedUpdater) error {
	var config configuration
	if policy != nil {
		var err error
		if config, err = policy.load(); err != nil {
			log.Print("using local defaults because the stored collection configuration could not be loaded")
		}
	}
	interval := config.interval(localInterval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastHost *hostInfo
	var lastHostAt time.Time
	for ctx.Err() == nil {
		if updater != nil && updater.step(ctx, config) {
			return nil
		}
		report := collector.sample(config)
		if updater != nil {
			report.ManagedUpdates = true
			report.UpdateResult = updater.last
		}
		if policy != nil {
			report.ConfigurationProtocol = configurationProtocol
		}
		report.ReportIntervalSeconds = int64((interval-1)/time.Second) + 1
		currentHost := collectHost()
		if lastHost == nil || *lastHost != currentHost || time.Since(lastHostAt) >= 5*time.Minute {
			report.Host = &currentHost
		}
		payload, err := json.Marshal(report)
		if err != nil {
			return fmt.Errorf("encode metrics: %w", err)
		}
		next, err := client.send(ctx, payload)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			lastHost = nil
			log.Printf("sample %s: %v", report.SampleID, err)
		} else {
			if report.Host != nil {
				lastHost = &currentHost
				lastHostAt = time.Now()
			}
			if policy != nil && next != nil && next.Version > config.Version {
				if err := policy.save(*next); err != nil {
					log.Printf("could not persist collection configuration %d: %v", next.Version, err)
				} else {
					config = *next
					if updated := config.interval(localInterval); updated != interval {
						interval = updated
						ticker.Reset(interval)
					}
					log.Printf("applied collection configuration %d", config.Version)
				}
			}
			log.Printf("reported sample %s", report.SampleID)
		}
		if once {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
	return nil
}
