package webrelay

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/publicrelay"
)

func (h *handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.routes.ServeHTTP(w, r) }

func (h *handler) refreshLoop(ctx context.Context) {
	if h.resolveRelays == nil {
		return
	}
	ticker := time.NewTicker(publicrelay.DirectoryRefreshInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := h.refreshDirectory(ctx, true); err != nil {
				log.Warnf("relay directory refresh failed: %v", err)
			}
		}
	}
}

func (h *handler) refreshDirectory(ctx context.Context, force bool) error {
	if h.resolveRelays == nil {
		return nil
	}
	h.refreshMu.Lock()
	defer h.refreshMu.Unlock()
	if !force && time.Now().Before(h.nextRefresh) {
		return nil
	}
	directory, err := h.resolveRelays(ctx)
	h.nextRefresh = time.Now().Add(publicrelay.DirectoryRefreshInterval)
	if err != nil {
		return err
	}
	if len(directory.Addresses) == 0 {
		return fmt.Errorf("relay directory is empty")
	}
	hosts := make([]string, len(directory.Addresses))
	for index, address := range directory.Addresses {
		if !publicrelay.ValidAddress(address) {
			return fmt.Errorf("invalid directory relay address")
		}
		hosts[index], _, _ = net.SplitHostPort(address)
		_, port, _ := net.SplitHostPort(address)
		if _, allowed := h.allowedPorts[port]; !allowed {
			return fmt.Errorf("directory relay control port %s is not allowed by --ports", port)
		}
	}
	for _, address := range directory.Previous {
		if !publicrelay.ValidAddress(address) {
			return fmt.Errorf("invalid previous directory relay address")
		}
	}
	h.routeMu.Lock()
	defer h.routeMu.Unlock()
	h.relayHosts = hosts
	h.compatibilityAddresses = slices.Clone(directory.Previous)
	h.runtimeConfig.RelayAddresses = slices.Clone(directory.Addresses)
	h.runtimeConfig.RelayCandidates = slices.Clone(directory.Previous)
	log.Debugf("web relay directory: source=%s addresses=%v", directory.Source, directory.Addresses)
	return nil
}

// The browser supplies the full control address along with its old index.
// Address authorization prevents stale indexes from moving a transfer to a
// different host, without turning the bridge into an arbitrary network proxy.
func (h *handler) acquireRelay(r *http.Request) (string, string, bool) {
	h.routeMu.Lock()
	defer h.routeMu.Unlock()
	port := strings.TrimSpace(r.URL.Query().Get("port"))
	if _, ok := h.allowedPorts[port]; !ok {
		return "", "", false
	}
	address := r.URL.Query().Get("address")
	if address == "" {
		index, err := strconv.Atoi(r.URL.Query().Get("relay"))
		if err != nil || index < 0 || index >= len(h.runtimeConfig.RelayAddresses) {
			return "", "", false
		}
		address = h.runtimeConfig.RelayAddresses[index]
	}
	if !slices.Contains(h.runtimeConfig.RelayAddresses, address) &&
		!slices.Contains(h.compatibilityAddresses, address) && h.activeAddresses[address] == 0 {
		return "", "", false
	}
	h.activeAddresses[address]++
	return address, port, true
}

func (h *handler) releaseRelay(address string) {
	h.routeMu.Lock()
	defer h.routeMu.Unlock()
	h.activeAddresses[address]--
	if h.activeAddresses[address] == 0 {
		delete(h.activeAddresses, address)
	}
}
