package main

import (
	"math/bits"
	"net"
	"time"

	gnet "github.com/shirou/gopsutil/v4/net"
)

type networkSample struct {
	at       time.Time
	counters map[string]interfaceCounter
}

type interfaceCounter struct {
	index int
	rx    uint64
	tx    uint64
}

func collectNetwork(selected map[string]bool) *networkSample {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	indexes := make(map[string]int)
	for _, iface := range interfaces {
		if (len(selected) == 0 && iface.Flags&net.FlagLoopback == 0) || selected[iface.Name] {
			indexes[iface.Name] = iface.Index
		}
	}
	if len(indexes) == 0 || (len(selected) > 0 && len(indexes) != len(selected)) {
		return nil
	}
	stats, err := gnet.IOCounters(true)
	if err != nil {
		return nil
	}
	current := &networkSample{at: time.Now(), counters: make(map[string]interfaceCounter, len(indexes))}
	for _, stat := range stats {
		if index, ok := indexes[stat.Name]; ok {
			current.counters[stat.Name] = interfaceCounter{index: index, rx: stat.BytesRecv, tx: stat.BytesSent}
		}
	}
	if len(current.counters) != len(indexes) {
		return nil
	}
	return current
}

func networkTotals(sample *networkSample) (*uint64, *uint64) {
	var rx, tx uint64
	for _, counter := range sample.counters {
		var rxOverflow, txOverflow uint64
		rx, rxOverflow = bits.Add64(rx, counter.rx, 0)
		tx, txOverflow = bits.Add64(tx, counter.tx, 0)
		if rxOverflow != 0 || txOverflow != 0 {
			return nil, nil
		}
	}
	return &rx, &tx
}

func networkRates(previous, current *networkSample) (*float64, *float64) {
	elapsed := current.at.Sub(previous.at).Seconds()
	if elapsed <= 0 || len(current.counters) != len(previous.counters) {
		return nil, nil
	}
	var rx, tx float64
	for name, counter := range current.counters {
		before, ok := previous.counters[name]
		if !ok || counter.index != before.index || counter.rx < before.rx || counter.tx < before.tx {
			return nil, nil
		}
		rx += float64(counter.rx - before.rx)
		tx += float64(counter.tx - before.tx)
	}
	return pointer(rx / elapsed), pointer(tx / elapsed)
}
