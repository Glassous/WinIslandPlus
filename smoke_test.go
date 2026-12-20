package main

import (
	"os"
	"testing"
)

func TestMedia(t *testing.T) {
	if os.Getenv("WINISLAND_SMTC_TEST") != "1" {
		t.Skip("requires an interactive Windows session")
	}
	if _, ok := checkMedia(); !ok {
		t.Fatal("Windows media service unavailable")
	}
}
