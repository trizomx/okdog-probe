package main

import (
	"testing"
	"time"
)

func TestNetworkRates(t *testing.T) {
	before := &networkSample{
		at: time.Unix(100, 0),
		counters: map[string]interfaceCounter{
			"eth0": {index: 2, rx: 10000, tx: 4000},
			"eth1": {index: 3, rx: 5000, tx: 2000},
		},
	}
	after := &networkSample{
		at: before.at.Add(2*time.Second + 500*time.Millisecond),
		counters: map[string]interfaceCounter{
			"eth0": {index: 2, rx: 11000, tx: 4000},
			"eth1": {index: 3, rx: 5500, tx: 2000},
		},
	}
	rx, tx := networkRates(before, after)
	if rx == nil || tx == nil || *rx != 600 || *tx != 0 {
		t.Fatal("expected 600 B/s receive rate and a real zero transmit rate")
	}

	t.Run("a growing interface cannot mask another interface reset", func(t *testing.T) {
		after.counters["eth0"] = interfaceCounter{index: 2, rx: 30000, tx: 4000}
		after.counters["eth1"] = interfaceCounter{index: 3, rx: 1, tx: 2000}
		if rx, tx := networkRates(before, after); rx != nil || tx != nil {
			t.Fatal("expected rates to be missing after an individual counter reset")
		}
	})
	t.Run("a replacement with the same name must establish a new baseline", func(t *testing.T) {
		after.counters["eth1"] = interfaceCounter{index: 8, rx: 10000, tx: 4000}
		if rx, tx := networkRates(before, after); rx != nil || tx != nil {
			t.Fatal("expected rates to be missing after a network interface changes")
		}
	})
}
