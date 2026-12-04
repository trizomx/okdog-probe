package main

import (
	"strings"
	"testing"
)

func TestSocketCountsIncludeIPv6AndKeepUnavailableSeparate(t *testing.T) {
	var tcp, udp *uint64
	readSocketCounts(strings.NewReader("sockets: used 60\nTCP: inuse 5 orphan 99\nUDP: inuse 0\n"), &tcp, &udp)
	readSocketCounts(strings.NewReader("TCP6: inuse 3\nUDP6: inuse 2\n"), &tcp, &udp)
	if tcp == nil || *tcp != 8 || udp == nil || *udp != 2 {
		t.Fatalf("unexpected socket counts: %v %v", tcp, udp)
	}
	tcp, udp = nil, nil
	readSocketCounts(strings.NewReader("TCP: inuse 0\nUDP6: inuse unknown\n"), &tcp, &udp)
	if tcp == nil || *tcp != 0 || udp != nil {
		t.Fatal("zero and unavailable sockets should remain distinguishable")
	}
}
