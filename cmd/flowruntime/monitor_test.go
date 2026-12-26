package main

import (
	"strings"
	"testing"

	"github.com/flowruntime/flowruntime/internal/ir"
)

func TestConfiguredMonitorDisabledByDefault(t *testing.T) {
	address, console, err := configuredMonitor(&ir.Program{}, "", "", "invalid")
	if err != nil || address != "" || console != nil {
		t.Fatalf("disabled configuration: address=%q monitor=%v err=%v", address, console, err)
	}
}

func TestConfiguredMonitorRejectsUnsafeSettings(t *testing.T) {
	program := &ir.Program{Service: "demo"}
	for _, tc := range []struct {
		address, password, capacity string
	}{
		{":8081", "test-monitor-password-long", "100"},
		{"0.0.0.0:8081", "test-monitor-password-long", "100"},
		{"[::]:8081", "test-monitor-password-long", "100"},
		{"localhost:8081", "test-monitor-password-long", "100"},
		{"127.0.0.1:0", "test-monitor-password-long", "100"},
		{"127.0.0.1:8081", "", "100"},
		{"127.0.0.1:8081", "test-monitor-password-long", "invalid"},
		{"127.0.0.1:8081", "test-monitor-password-long", "0"},
	} {
		addr, monitor, err := configuredMonitor(program, tc.address, tc.password, tc.capacity)
		if err == nil || monitor != nil || addr != "" {
			t.Fatalf("accepted unsafe monitor settings: address=%q capacity=%q", tc.address, tc.capacity)
		}
		if tc.password != "" && strings.Contains(err.Error(), tc.password) {
			t.Fatal("monitor configuration error leaks password")
		}
	}
}

func TestConfiguredMonitorLoopback(t *testing.T) {
	for _, address := range []string{"127.0.0.1:8081", "[::1]:8081"} {
		got, console, err := configuredMonitor(&ir.Program{Service: "demo"}, address, "test-monitor-password-long", "100")
		if err != nil || console == nil || got != address {
			t.Fatalf("monitor on %q: address=%q console=%v err=%v", address, got, console, err)
		}
	}
}
