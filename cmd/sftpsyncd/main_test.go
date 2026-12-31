package main

import (
	"bytes"
	"testing"
)

func TestPrintVersionIfAsked(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-version"}} {
		t.Run(args[0], func(t *testing.T) {
			var out bytes.Buffer
			if !printVersionIfAsked(args, &out) {
				t.Fatal("printVersionIfAsked returned false, want true")
			}
			if out.String() != version+"\n" {
				t.Fatalf("output = %q, want %q", out.String(), version+"\n")
			}
		})
	}
}

func TestPrintVersionIfAskedIgnoresOtherArgs(t *testing.T) {
	var out bytes.Buffer
	if printVersionIfAsked([]string{"--config", "x.yaml"}, &out) {
		t.Fatal("printVersionIfAsked returned true for unrelated args")
	}
	if out.String() != "" {
		t.Fatalf("output = %q, want no output", out.String())
	}
}
