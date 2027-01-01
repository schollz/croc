package models

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestConstants(t *testing.T) {
	if TCP_BUFFER_SIZE != 1024*64 {
		t.Errorf("TCP_BUFFER_SIZE = %d, want %d", TCP_BUFFER_SIZE, 1024*64)
	}

	if DEFAULT_PORT != "9009" {
		t.Errorf("DEFAULT_PORT = %s, want %s", DEFAULT_PORT, "9009")
	}

	if DEFAULT_PASSPHRASE != "pass123" {
		t.Errorf("DEFAULT_PASSPHRASE = %s, want %s", DEFAULT_PASSPHRASE, "pass123")
	}
}

func TestPublicDNSServers(t *testing.T) {
	if len(publicDNS) == 0 {
		t.Error("publicDNS list should not be empty")
	}

	// Check that we have both IPv4 and IPv6 servers
	hasIPv4 := false
	hasIPv6 := false

	for _, dns := range publicDNS {
		if strings.Contains(dns, "[") {
			hasIPv6 = true
		} else {
			hasIPv4 = true
		}
	}

	if !hasIPv4 {
		t.Error("publicDNS should contain IPv4 servers")
	}

	if !hasIPv6 {
		t.Error("publicDNS should contain IPv6 servers")
	}

	// Verify known DNS servers are present
	expectedServers := []string{
		"1.1.1.1",        // Cloudflare
		"8.8.8.8",        // Google
		"9.9.9.9",        // Quad9
		"208.67.220.220", // OpenDNS
	}

	for _, expected := range expectedServers {
		found := slices.Contains(publicDNS, expected)
		if !found {
			t.Errorf("Expected DNS server %s not found in publicDNS", expected)
		}
	}
}

func TestLocalLookupIP(t *testing.T) {
	tests := []struct {
		name    string
		address string
		wantErr bool
	}{
		{
			name:    "localhost",
			address: "localhost",
			wantErr: false,
		},
		{
			name:    "invalid hostname",
			address: "this-hostname-should-not-exist-12345",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip, err := localLookupIP(tt.address)

			if (err != nil) != tt.wantErr {
				t.Errorf("localLookupIP() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if !tt.wantErr && ip == "" {
				t.Error("localLookupIP() returned empty IP for valid hostname")
			}

			if !tt.wantErr {
				// Verify it's a valid IP address
				if net.ParseIP(ip) == nil {
					t.Errorf("localLookupIP() returned invalid IP: %s", ip)
				}
			}
		})
	}
}

func TestRemoteLookupIPTimeout(t *testing.T) {
	// Test with an invalid DNS server that should timeout
	start := time.Now()
	_, err := remoteLookupIP("example.com", "192.0.2.1")
	duration := time.Since(start)

	// Should timeout within reasonable time (we set 500ms timeout)
	if duration > time.Second {
		t.Errorf("remoteLookupIP took too long: %v", duration)
	}

	if err == nil {
		t.Error("remoteLookupIP should have failed with invalid DNS server")
	}
}

func TestLookupFunction(t *testing.T) {
	// Test the main lookup function
	tests := []struct {
		name    string
		address string
		wantErr bool
	}{
		{
			name:    "localhost",
			address: "localhost",
			wantErr: false,
		},
		{
			name:    "invalid hostname",
			address: "this-hostname-should-definitely-not-exist-98765",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ip, err := lookup(t.Context(), tt.address)

			if (err != nil) != tt.wantErr {
				t.Errorf("lookup() error = %v, wantErr %v", err, tt.wantErr)
				return
			}

			if !tt.wantErr && ip == "" {
				t.Error("lookup() returned empty IP for valid hostname")
			}

			if !tt.wantErr {
				// Verify it's a valid IP address
				if net.ParseIP(ip) == nil {
					t.Errorf("lookup() returned invalid IP: %s", ip)
				}
			}
		})
	}
}

func TestGetConfigFile(t *testing.T) {
	fname, err := getConfigFile(false)
	if err != nil {
		t.Skip("Could not get config directory")
	}

	if !strings.HasSuffix(fname, "internal-dns") {
		t.Errorf("Expected config file to end with 'internal-dns', got %s", fname)
	}
}

func TestDefaultRelaysKeepHostnames(t *testing.T) {
	for _, address := range []string{DEFAULT_RELAY, DEFAULT_RELAY6} {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			t.Fatal(err)
		}
		if host == "" || net.ParseIP(host) != nil {
			t.Fatalf("default relay must retain its hostname, got %q", address)
		}
		if port != DEFAULT_PORT {
			t.Fatalf("relay port = %q, want %q", port, DEFAULT_PORT)
		}
	}
}

func TestResolveRelayAddress(t *testing.T) {
	old := INTERNAL_DNS
	t.Cleanup(func() { INTERNAL_DNS = old })
	for _, internal := range []bool{false, true} {
		INTERNAL_DNS = internal
		addresses := []string{"127.0.0.1:9009", "[::1]:9009"}
		if !internal {
			addresses = append(addresses, "relay.invalid:9009")
		}
		for _, address := range addresses {
			got, err := ResolveRelayAddress(t.Context(), address)
			if err != nil || got != address {
				t.Fatalf("ResolveRelayAddress(%q), internal=%v = %q, %v", address, internal, got, err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := ResolveRelayAddress(ctx, "relay.invalid:9009")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled DNS lookup returned %v", err)
	}
}

func TestConfigureInternalDNS(t *testing.T) {
	tests := []struct {
		name           string
		initialSaved   bool
		args           []string
		wantInternal   bool
		wantSavedAfter bool
	}{
		{
			name:           "remember without internal-dns does not enable or save it",
			args:           []string{"--remember", "--yes", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "remember without internal-dns clears previously saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "internal-dns before remember saves marker",
			args:           []string{"--internal-dns", "--remember", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "remember before internal-dns saves marker",
			args:           []string{"--remember", "--internal-dns", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "explicit internal-dns=false overrides saved marker without deleting it",
			initialSaved:   true,
			args:           []string{"--internal-dns=false", "send", "file.txt"},
			wantInternal:   false,
			wantSavedAfter: true,
		},
		{
			name:           "single-dash and explicit boolean values work",
			args:           []string{"-internal-dns=true", "-remember=true", "send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "flags after double-dash are ignored",
			args:           []string{"send", "--", "--remember", "--internal-dns"},
			wantInternal:   false,
			wantSavedAfter: false,
		},
		{
			name:           "help with remember does not modify saved marker",
			initialSaved:   true,
			args:           []string{"--remember", "--help"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
		{
			name:           "help with remember and internal-dns does not create marker",
			args:           []string{"--remember", "--internal-dns", "--help"},
			wantInternal:   true,
			wantSavedAfter: false,
		},
		{
			name:           "no flags preserves saved marker",
			initialSaved:   true,
			args:           []string{"send", "file.txt"},
			wantInternal:   true,
			wantSavedAfter: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			old := INTERNAL_DNS
			t.Cleanup(func() { INTERNAL_DNS = old })

			configDir := t.TempDir()
			t.Setenv("CROC_CONFIG_DIR", configDir)
			marker := filepath.Join(configDir, "internal-dns")
			if tt.initialSaved {
				if err := os.WriteFile(marker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}

			configureInternalDNS(tt.args)

			if INTERNAL_DNS != tt.wantInternal {
				t.Errorf("INTERNAL_DNS = %v, want %v", INTERNAL_DNS, tt.wantInternal)
			}
			_, err := os.Stat(marker)
			saved := err == nil
			if saved != tt.wantSavedAfter {
				t.Errorf("saved internal-dns marker exists = %v, want %v", saved, tt.wantSavedAfter)
			}
		})
	}
}
