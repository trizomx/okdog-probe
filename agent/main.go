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

var agentVersion = "0.1.0"

func main() {
	flags := flag.NewFlagSet("okdog-agent", flag.ExitOnError)
	endpoint := flags.String("endpoint", os.Getenv("OKDOG_AGENT_ENDPOINT"), "Full URL of the report endpoint")
	uuidFile := flags.String("uuid-file", os.Getenv("OKDOG_AGENT_UUID_FILE"), "Path to the persistent Agent UUID file")
	interval := flags.Duration("interval", 30*time.Second, "Time between samples")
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
	client.agentUUID, err = loadAgentUUID(*uuidFile)
	if err != nil {
		log.Fatalf("load Agent identity: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	collector := &collector{mounts: mounts, interfaces: interfaces}
	if err := run(ctx, collector, client, *interval, *once); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, collector *collector, client *reporter, interval time.Duration, once bool) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastHost *hostInfo
	var config configuration
	for ctx.Err() == nil {
		report := collector.sample(config)
		currentHost := collectHost()
		if lastHost == nil || *lastHost != currentHost {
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
			log.Printf("sample %s: %v", report.SampleID, err)
		} else {
			lastHost = &currentHost
			if next != nil && next.Version > config.Version {
				config = *next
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
