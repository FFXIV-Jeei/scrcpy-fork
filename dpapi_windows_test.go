//go:build windows

package main

import "testing"

func TestDPAPIRoundTrip(t *testing.T) {
	enc, err := protectString("1234пин")
	if err != nil {
		t.Fatal(err)
	}
	got, err := unprotectString(enc)
	if err != nil || got != "1234пин" {
		t.Fatalf("roundtrip: %q %v", got, err)
	}
}
