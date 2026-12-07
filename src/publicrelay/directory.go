package publicrelay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/utils"
)

const DirectoryName = "relays.getcroc.com"
const DirectoryRefreshInterval = time.Minute
const DirectoryLookupTimeout = 3 * time.Second

// Directory is an operation's snapshot. Never filter or reorder Addresses
// based on reachability: peers must hash against the same complete list.
type Directory struct {
	Addresses []string  `json:"addresses"`
	Previous  []string  `json:"previous,omitempty"`
	FetchedAt time.Time `json:"fetchedAt"`
	Source    string    `json:"-"`
}

func (d Directory) Candidates(code string) []string {
	addresses := LegacyCandidates(code, d.Addresses)
	for _, address := range d.Previous {
		if !slices.Contains(addresses, address) {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

// Resolver allows tests and embedders to provide DNS and cache storage.
// An empty CacheFile disables persistence. Explicit relays bypass this resolver.
type Resolver struct {
	LookupTXT func(context.Context, string) ([]string, error)
	CacheFile string
}

func DefaultResolver() Resolver {
	resolver := Resolver{LookupTXT: comm.LookupTXT}
	if directory, err := utils.GetConfigDir(false); err == nil {
		resolver.CacheFile = filepath.Join(directory, "relay-directory.json")
	}
	return resolver
}

// Resolve prefers DNS and uses the frozen legacy pool on a lookup failure.
// Saved DNS addresses remain compatibility candidates, never the primary pool.
func (r Resolver) Resolve(ctx context.Context) (Directory, error) {
	directory, err := r.Lookup(ctx)
	if err == nil {
		return directory, nil
	}
	if ctx.Err() != nil {
		return Directory{}, ctx.Err()
	}
	log.Debugf("relay directory DNS unavailable; using four-relay fallback: %v", err)
	previous := r.cached()
	return Directory{Addresses: FallbackRelays(), Previous: previousAddresses(FallbackRelays(), previous.Addresses, previous.Previous), Source: "fallback"}, nil
}

// Lookup requires a fresh successful DNS lookup; health checks use this so a
// broken published directory cannot silently pass by checking fallback relays.
func (r Resolver) Lookup(ctx context.Context) (Directory, error) {
	lookup := r.LookupTXT
	if lookup == nil {
		lookup = comm.LookupTXT
	}
	lookupCtx, cancel := context.WithTimeout(ctx, DirectoryLookupTimeout)
	defer cancel()
	records, err := lookup(lookupCtx, DirectoryName)
	if err != nil {
		return Directory{}, fmt.Errorf("lookup %s TXT: %w", DirectoryName, err)
	}
	if err := lookupCtx.Err(); err != nil {
		return Directory{}, err
	}
	addresses, err := ParseDirectory(records)
	if err != nil {
		return Directory{}, err
	}
	previous := r.cached()
	directory := Directory{Addresses: addresses, Previous: previousAddresses(addresses, previous.Addresses, previous.Previous), FetchedAt: time.Now().UTC(), Source: "dns"}
	if r.CacheFile != "" {
		if err := r.save(directory); err != nil {
			log.Debugf("could not save relay directory: %v", err)
		}
	}
	log.Debugf("resolved %d public relays from %s TXT", len(addresses), DirectoryName)
	return directory, nil
}

func ValidAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	number, portErr := strconv.Atoi(port)
	return err == nil && host != "" && !strings.ContainsAny(host, "/?#@ \t\r\n\\") && portErr == nil && number >= 1 && number <= 65535 && strconv.Itoa(number) == port && net.JoinHostPort(host, port) == address
}

func validateAddresses(addresses []string) error {
	if len(addresses) == 0 || len(addresses) > 64 {
		return errors.New("relay directory must contain 1 to 64 addresses")
	}
	seen := make(map[string]bool)
	for _, address := range addresses {
		key := strings.ToLower(address)
		if !ValidAddress(address) || seen[key] {
			return errors.New("relay directory contains an invalid or duplicate address")
		}
		seen[key] = true
	}
	return nil
}

func ParseDirectory(records []string) ([]string, error) {
	const prefix = "v=croc1;relays="
	var addresses []string
	for _, record := range records {
		record = strings.TrimSpace(record)
		if !strings.HasPrefix(record, prefix) {
			continue
		}
		if addresses != nil {
			return nil, errors.New("multiple croc relay directory TXT records")
		}
		if len(record) > 16384 {
			return nil, errors.New("relay directory TXT record is too large")
		}
		addresses = strings.Split(strings.TrimPrefix(record, prefix), ",")
		for index := range addresses {
			addresses[index] = strings.TrimSpace(addresses[index])
		}
	}
	if err := validateAddresses(addresses); err != nil {
		return nil, fmt.Errorf("invalid %s TXT: %w", DirectoryName, err)
	}
	return addresses, nil
}

func (r Resolver) cached() Directory {
	var directory Directory
	if r.CacheFile == "" {
		return directory
	}
	bytes, err := os.ReadFile(r.CacheFile)
	if err != nil || len(bytes) > 65536 || json.Unmarshal(bytes, &directory) != nil || validateAddresses(directory.Addresses) != nil {
		return Directory{}
	}
	for _, address := range directory.Previous {
		if !ValidAddress(address) {
			return Directory{}
		}
	}
	return directory
}

func previousAddresses(current []string, groups ...[]string) []string {
	return slices.DeleteFunc(uniqueAddresses(groups...), func(address string) bool { return slices.Contains(current, address) })
}

func uniqueAddresses(groups ...[]string) []string {
	var addresses []string
	for _, group := range groups {
		for _, address := range group {
			if !slices.Contains(addresses, address) && len(addresses) < 128 {
				addresses = append(addresses, address)
			}
		}
	}
	return addresses
}

func (r Resolver) save(directory Directory) error {
	bytes, err := json.Marshal(directory)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.CacheFile), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(r.CacheFile), ".relay-directory-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(bytes); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), r.CacheFile)
}
