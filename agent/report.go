package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type report struct {
	SampleID                    string     `json:"sample_id"`
	SampledAt                   time.Time  `json:"sampled_at"`
	BootTime                    *time.Time `json:"boot_time"`
	UptimeSeconds               *uint64    `json:"uptime_seconds"`
	CPUUsagePct                 *float64   `json:"cpu_usage_pct"`
	Load1                       *float64   `json:"load_1"`
	Load5                       *float64   `json:"load_5"`
	Load15                      *float64   `json:"load_15"`
	MemoryTotalBytes            *uint64    `json:"memory_total_bytes"`
	MemoryUsedBytes             *uint64    `json:"memory_used_bytes"`
	SwapTotalBytes              *uint64    `json:"swap_total_bytes"`
	SwapUsedBytes               *uint64    `json:"swap_used_bytes"`
	Disks                       []diskInfo `json:"disks"`
	NetworkRXBytesTotal         *uint64    `json:"network_rx_bytes_total"`
	NetworkTXBytesTotal         *uint64    `json:"network_tx_bytes_total"`
	NetworkRXBytesPerSecond     *float64   `json:"network_rx_bytes_per_second"`
	NetworkTXBytesPerSecond     *float64   `json:"network_tx_bytes_per_second"`
	AppliedConfigurationVersion uint64     `json:"applied_configuration_version"`
	Host                        *hostInfo  `json:"host,omitempty"`
}

type hostInfo struct {
	OSName         string `json:"os_name,omitempty"`
	OSVersion      string `json:"os_version,omitempty"`
	Arch           string `json:"arch"`
	CPUModel       string `json:"cpu_model,omitempty"`
	LogicalCores   int    `json:"logical_cores"`
	Virtualization string `json:"virtualization,omitempty"`
	AgentVersion   string `json:"agent_version"`
}

type diskInfo struct {
	MountPoint string  `json:"mount_point"`
	TotalBytes *uint64 `json:"total_bytes"`
	UsedBytes  *uint64 `json:"used_bytes"`
}

type configuration struct {
	Version uint64           `json:"version"`
	Metrics map[string]*bool `json:"metrics"`
}

func (config configuration) enabled(metric string) bool {
	enabled := config.Metrics[metric]
	return enabled == nil || *enabled
}

func (config configuration) valid() bool {
	if config.Version == 0 {
		return false
	}
	for metric, enabled := range config.Metrics {
		switch metric {
		case "cpu", "load", "memory", "swap", "disk", "network", "uptime":
			if enabled == nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

type reporter struct {
	url       string
	token     string
	agentUUID string
	client    *http.Client
}

func newReporter(endpoint, token string) (*reporter, error) {
	target, err := url.Parse(endpoint)
	if err != nil || target.Hostname() == "" || target.User != nil || target.Fragment != "" {
		return nil, errors.New("a valid report endpoint is required")
	}
	isLoopback := target.Hostname() == "localhost" || net.ParseIP(target.Hostname()).IsLoopback()
	if target.Scheme != "https" && !(target.Scheme == "http" && isLoopback) {
		return nil, errors.New("the endpoint must use HTTPS or loopback HTTP")
	}
	if token == "" || strings.ContainsFunc(token, func(c rune) bool { return c < '!' || c > '~' }) {
		return nil, errors.New("OKDOG_AGENT_TOKEN must contain the Agent access secret")
	}
	return &reporter{
		url:   target.String(),
		token: token,
		client: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (reporter *reporter) send(ctx context.Context, payload []byte) (*configuration, error) {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt) * time.Second):
			}
		}
		var config *configuration
		var retry bool
		config, retry, err = reporter.post(ctx, payload)
		if !retry || ctx.Err() != nil {
			return config, err
		}
	}
	return nil, err
}

func (reporter *reporter) post(ctx context.Context, payload []byte) (*configuration, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reporter.url, bytes.NewReader(payload))
	if err != nil {
		return nil, false, errors.New("could not construct the report request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Client-Secret", reporter.token)
	req.Header.Set("Client-UUID", reporter.agentUUID)
	resp, err := reporter.client.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return nil, true, fmt.Errorf("report request failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		retry := resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500
		return nil, retry, fmt.Errorf("receiver returned HTTP %d", resp.StatusCode)
	}
	const maxResponseBytes = 16 * 1024
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil || len(body) > maxResponseBytes {
		log.Print("ignored unreadable report response")
		return nil, false, nil
	}
	if body := bytes.TrimSpace(body); len(body) > 0 {
		var response struct {
			Configuration *configuration `json:"configuration"`
		}
		err := json.Unmarshal(body, &response)
		if err != nil || (response.Configuration != nil && !response.Configuration.valid()) {
			log.Print("ignored invalid collection configuration")
			return nil, false, nil
		}
		return response.Configuration, false, nil
	}
	return nil, false, nil
}
