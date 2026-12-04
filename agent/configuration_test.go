package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestConfigurationRejectsUnsupportedFieldsAndUnsafeIntervals(t *testing.T) {
	for _, fixture := range []string{
		`{"version":1,"metrics":{},"command":"unsupported"}`,
		`{"version":1,"metrics":{},"endpoint":"https://example.invalid"}`,
		`{"version":1,"metrics":{"filesystem":true}}`,
		`{"version":1,"metrics":{"network":null}}`,
		`{"version":1,"metrics":{"network":"false"}}`,
		`{"version":1,"report_interval_seconds":0}`,
		`{"version":1,"report_interval_seconds":61}`,
		`{"version":9007199254740992,"metrics":{}}`,
	} {
		if _, err := decodeConfiguration([]byte(fixture)); err == nil {
			t.Fatalf("accepted unsupported configuration: %s", fixture)
		}
	}
}

func TestConfigurationPersistenceBeforeAcknowledgement(t *testing.T) {
	reports := make(chan report, 4)
	agentUUID := newUUID()
	payload := `{"version":4,"report_interval_seconds":2,"metrics":{"memory":false}}`
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var sample report
		if err := json.NewDecoder(req.Body).Decode(&sample); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		reports <- sample
		fmt.Fprintf(w, `{"agent_uuid":%q,"configuration":%s}`, agentUUID, payload)
	}))
	defer receiver.Close()

	client, err := newReporter(receiver.URL, "local-test-secret")
	if err != nil {
		t.Fatal(err)
	}
	client.agentUUID = agentUUID
	uuidPath := filepath.Join(t.TempDir(), "uuid")
	c := &collector{}
	runOnce := func() report {
		store, err := openPolicyStore(uuidPath, client.url, client.agentUUID)
		if err != nil {
			t.Fatal(err)
		}
		defer store.lock.Close()
		if err := run(context.Background(), c, client, 3*time.Second, true, store, nil); err != nil {
			t.Fatal(err)
		}
		return <-reports
	}

	// Simulate a disk write failure. The report succeeds, but no version may be acknowledged.
	policyPath := uuidPath + ".policy.json"
	if err := os.Mkdir(policyPath, 0700); err != nil {
		t.Fatal(err)
	}
	if sample := runOnce(); sample.AppliedConfigurationVersion != 0 {
		t.Fatalf("acknowledged policy before saving it: %+v", sample)
	}
	if err := os.Remove(policyPath); err != nil {
		t.Fatal(err)
	}
	if sample := runOnce(); sample.AppliedConfigurationVersion != 0 {
		t.Fatalf("policy was not re-requested: %+v", sample)
	}

	// Reopening the store simulates starting another process after saving and before reporting.
	if sample := runOnce(); sample.AppliedConfigurationVersion != 4 ||
		sample.ReportIntervalSeconds != 2 || sample.MemoryTotalBytes != nil ||
		sample.ConfigurationProtocol != configurationProtocol {
		t.Fatalf("did not report the persisted configuration: %+v", sample)
	}
	// The receiver repeats the same version. The applied version stays stable.
	if sample := runOnce(); sample.AppliedConfigurationVersion != 4 {
		t.Fatalf("did not handle duplicate delivery: %+v", sample)
	}
	info, err := os.Stat(policyPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected a private policy file: %v %v", info, err)
	}

	otherSite, err := openPolicyStore(uuidPath, "https://other.example.invalid", agentUUID)
	if err != nil {
		t.Fatal(err)
	}
	defer otherSite.lock.Close()
	if config, err := otherSite.load(); err != nil || config.Version != 0 {
		t.Fatalf("inherited another endpoint's policy: %+v, %v", config, err)
	}
}

func TestDefaultCollectionEnablesOnlyTheSixPrimaryMetrics(t *testing.T) {
	config := configuration{}
	for _, metric := range []string{"cpu", "memory", "disk", "process", "network", "connections"} {
		if !config.enabled(metric) {
			t.Errorf("%s should be enabled by default", metric)
		}
	}
	for _, metric := range []string{"load", "swap", "uptime", "gpu", "temperature"} {
		if config.enabled(metric) {
			t.Errorf("%s should be opt-in", metric)
		}
	}
	config.Metrics = map[string]*bool{"gpu": pointer(true), "connections": pointer(false)}
	if !config.enabled("gpu") || config.enabled("connections") {
		t.Fatal("explicit configuration should override defaults")
	}
}
