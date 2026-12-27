package croc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/peerdiscovery"
)

const (
	relayHappyEyeballsDelay       = 50 * time.Millisecond
	relayDiscoveryStagger         = 75 * time.Millisecond
	firstRelayCandidateTimeout    = 6 * time.Second
	fallbackRelayCandidateTimeout = 3 * time.Second
	localControlDialTimeout       = time.Second
	localCandidateProbeBudget     = 3 * time.Second
	localDataPortProbeTimeout     = 1500 * time.Millisecond
	maxProbedRelayDataPorts       = 8
)

func relayCandidateTimeout(index int) time.Duration {
	if index == 0 {
		// Give the code-selected relay time for relay authentication and
		// the peer's authenticated probe on high-latency connections.
		return firstRelayCandidateTimeout
	}
	return fallbackRelayCandidateTimeout
}

type rawRelayDialResult struct {
	connection *comm.Comm
	address    string
	err        error
}

type relayControlResult struct {
	connection         *comm.Comm
	address            string
	banner             string
	externalIP         string
	capability         string
	probeAuthenticated bool
	localIPs           []string
}

// Compatibility lookups are sequential: different public hostnames can point
// to the same relay, and simultaneous room joins could pair two receivers with
// one another. A TCP/relay handshake alone never selects a candidate.
func (c *Client) connectReceiverPublicRelayControl(ctx context.Context, addresses ...string) (relayControlResult, error) {
	if len(c.Options.RelayCandidates) == 0 || c.Options.IP != "" || c.Options.OnlyLocal {
		return c.connectRelayControlContext(ctx, addresses...)
	}
	var failures []error
	for i, address := range c.Options.RelayCandidates {
		if err := ctx.Err(); err != nil {
			return relayControlResult{}, err
		}
		attemptCtx, cancel := context.WithTimeout(ctx, relayCandidateTimeout(i))
		route, err := c.connectRelayControlContext(attemptCtx, address)
		if err == nil {
			stopClose := context.AfterFunc(attemptCtx, route.connection.Close)
			route.localIPs, err = c.requestLocalIPs(route.connection, func(conn *comm.Comm) ([]byte, error) {
				return receiveControlFrameWithBudget(conn, localProbeReadTimeout)
			})
			stopped := stopClose()
			if err == nil && stopped && attemptCtx.Err() == nil {
				cancel()
				route.probeAuthenticated = true
				return route, nil
			}
			if err == nil {
				err = attemptCtx.Err()
			}
			route.connection.Close()
		}
		cancel()
		failures = append(failures, fmt.Errorf("%s: %w", address, err))
	}
	return relayControlResult{}, fmt.Errorf("could not authenticate a sender on the known relays: %w", errors.Join(failures...))
}

type receiverRelayAttempt struct {
	result relayControlResult
	local  bool
	err    error
}

func raceRelayTCP(ctx context.Context, addresses []string, timeout, stagger time.Duration) (*comm.Comm, string, error) {
	return raceRelayTCPWithDialer(ctx, addresses, timeout, stagger, func(ctx context.Context, address string, timeout time.Duration) (*comm.Comm, error) {
		return comm.NewConnectionContext(ctx, address, timeout)
	})
}

func raceRelayTCPWithDialer(ctx context.Context, addresses []string, timeout, stagger time.Duration, dial func(context.Context, string, time.Duration) (*comm.Comm, error)) (*comm.Comm, string, error) {
	unique := make([]string, 0, len(addresses))
	for _, address := range addresses {
		address = normalizeRelayAddress(address)
		if address == "" {
			continue
		}
		seen := slices.Contains(unique, address)
		if !seen {
			unique = append(unique, address)
		}
	}
	if len(unique) == 0 {
		return nil, "", errors.New("found no addresses to connect")
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan rawRelayDialResult)
	for i, address := range unique {
		delay := time.Duration(i) * stagger
		go func(address string, delay time.Duration) {
			if delay > 0 {
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-ctx.Done():
					return
				}
			}
			connection, err := dial(ctx, address, timeout)
			result := rawRelayDialResult{connection: connection, address: address, err: err}
			select {
			case results <- result:
			case <-ctx.Done():
				if connection != nil {
					connection.Close()
				}
			}
		}(address, delay)
	}

	var failures []error
	for range unique {
		select {
		case result := <-results:
			if result.err == nil && result.connection != nil {
				cancel()
				return result.connection, result.address, nil
			}
			failures = append(failures, fmt.Errorf("%s: %w", result.address, result.err))
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	return nil, "", errors.Join(failures...)
}

func (c *Client) connectRelayControl(addresses ...string) (relayControlResult, error) {
	ctx := context.Background()
	if c != nil && c.stop != nil && c.stop.ctx != nil {
		ctx = c.stop.ctx
	}
	return c.connectRelayControlContext(ctx, addresses...)
}

func (c *Client) connectRelayControlContext(ctx context.Context, addresses ...string) (relayControlResult, error) {
	connection, address, err := raceRelayTCP(ctx, addresses, 5*time.Second, relayHappyEyeballsDelay)
	if err != nil {
		return relayControlResult{}, err
	}
	stopClose := context.AfterFunc(ctx, connection.Close)
	banner, externalIP, capability, err := tcp.HandshakeTCPServerCapability(connection, c.Options.RelayPassword, c.Options.RoomName)
	closeStopped := stopClose()
	if ctxErr := ctx.Err(); ctxErr != nil {
		connection.Close()
		return relayControlResult{}, ctxErr
	}
	if err != nil {
		connection.Close()
		return relayControlResult{}, err
	}
	if !closeStopped {
		connection.Close()
		return relayControlResult{}, context.Canceled
	}
	return relayControlResult{
		connection: connection,
		address:    address,
		banner:     banner,
		externalIP: externalIP,
		capability: capability,
	}, nil
}

type localRelayProbeResult struct {
	result    relayControlResult
	join      func(room string) error
	stopClose func() bool
	err       error
}

func isLocalRelayAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.Split(host, "%")[0])
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

func probeRelayDataPorts(ctx context.Context, host string, ports []string, dial func(context.Context, string) error) bool {
	if len(ports) == 0 {
		return false
	}
	limit := min(len(ports), maxProbedRelayDataPorts)
	trimmed := make([]string, limit)
	for i, rawPort := range ports[:limit] {
		port := strings.TrimSpace(rawPort)
		if port == "" {
			return false
		}
		trimmed[i] = port
	}
	probeCtx, cancel := context.WithTimeout(ctx, localDataPortProbeTimeout)
	defer cancel()
	results := make(chan error, limit)
	for _, port := range trimmed {
		go func(p string) {
			results <- dial(probeCtx, net.JoinHostPort(host, p))
		}(port)
	}
	for range limit {
		select {
		case err := <-results:
			if err != nil {
				cancel()
				return false
			}
		case <-probeCtx.Done():
			return false
		}
	}
	return true
}

func dialLocalRelayDataPort(ctx context.Context, address string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err == nil {
		conn.Close()
	}
	return err
}

// connectLocalRelayControlContext authenticates against candidate local relays
// in parallel. For private, loopback, and link-local candidates it pauses
// before sending the room name, verifies the advertised data ports accept TCP
// connections, and joins the room on only the winning socket so unreachable
// data ports never consume the sender's room.
func (c *Client) connectLocalRelayControlContext(ctx context.Context, addresses ...string) (relayControlResult, error) {
	unique := make([]string, 0, len(addresses))
	for _, address := range addresses {
		address = normalizeRelayAddress(address)
		if address == "" || slices.Contains(unique, address) {
			continue
		}
		unique = append(unique, address)
	}
	if len(unique) == 0 {
		return relayControlResult{}, errors.New("found no addresses to connect")
	}

	probeCtx, cancelProbes := context.WithTimeout(ctx, localCandidateProbeBudget)
	defer cancelProbes()

	results := make(chan localRelayProbeResult, len(unique))
	for i, address := range unique {
		delay := time.Duration(i) * relayHappyEyeballsDelay
		go func(addr string, delay time.Duration) {
			if delay > 0 {
				timer := time.NewTimer(delay)
				defer timer.Stop()
				select {
				case <-timer.C:
				case <-probeCtx.Done():
					results <- localRelayProbeResult{err: fmt.Errorf("%s: %w", addr, probeCtx.Err())}
					return
				}
			}
			connection, err := comm.NewConnectionContext(probeCtx, addr, localControlDialTimeout)
			if err != nil {
				results <- localRelayProbeResult{err: fmt.Errorf("%s: %w", addr, err)}
				return
			}
			stopClose := context.AfterFunc(probeCtx, connection.Close)
			banner, externalIP, capability, join, err := tcp.HandshakeTCPServerBeforeRoom(connection, c.Options.RelayPassword)
			if err != nil {
				stopClose()
				connection.Close()
				results <- localRelayProbeResult{err: fmt.Errorf("%s: %w", addr, err)}
				return
			}
			if isLocalRelayAddress(addr) {
				host, _, _ := net.SplitHostPort(addr)
				if !probeRelayDataPorts(probeCtx, host, strings.Split(banner, ","), dialLocalRelayDataPort) {
					stopClose()
					connection.Close()
					if probeCtx.Err() != nil {
						results <- localRelayProbeResult{err: fmt.Errorf("%s: %w", addr, probeCtx.Err())}
					} else {
						results <- localRelayProbeResult{err: fmt.Errorf("%s: advertised data ports unreachable", addr)}
					}
					return
				}
			}
			results <- localRelayProbeResult{
				result: relayControlResult{
					connection: connection,
					address:    addr,
					banner:     banner,
					externalIP: externalIP,
					capability: capability,
				},
				join:      join,
				stopClose: stopClose,
			}
		}(address, delay)
	}

	var failures []error
	for range unique {
		select {
		case cand := <-results:
			if cand.err != nil {
				failures = append(failures, cand.err)
				continue
			}
			if cand.join != nil {
				if err := cand.join(c.Options.RoomName); err != nil {
					cand.stopClose()
					cand.result.connection.Close()
					failures = append(failures, fmt.Errorf("%s: %w", cand.result.address, err))
					continue
				}
			}
			stopped := cand.stopClose()
			if !stopped || ctx.Err() != nil {
				cand.result.connection.Close()
				if err := ctx.Err(); err != nil {
					return relayControlResult{}, err
				}
				return relayControlResult{}, probeCtx.Err()
			}
			return cand.result, nil
		case <-ctx.Done():
			return relayControlResult{}, ctx.Err()
		}
	}
	return relayControlResult{}, errors.Join(failures...)
}

func discoveredRelayAddresses(discoveries []peerdiscovery.Discovered) []string {
	var addresses []string
	for _, discovery := range discoveries {
		if !bytes.HasPrefix(discovery.Payload, []byte("croc")) {
			continue
		}
		port := string(bytes.TrimPrefix(discovery.Payload, []byte("croc")))
		if port == "" {
			port = models.DEFAULT_PORT
		}
		addresses = append(addresses, net.JoinHostPort(discovery.Address, port))
	}
	return addresses
}

// connectReceiverRelayControl overlaps LAN discovery with the public relay
// dial. Only the winning raw address joins a room within each route attempt,
// and every losing authenticated connection is closed.
func (c *Client) connectReceiverRelayControl(publicAddresses ...string) (relayControlResult, bool, error) {
	routeCtx, cancel := context.WithCancel(c.stop.ctx)
	defer cancel()
	attempts := make(chan receiverRelayAttempt)
	discoveryResults := make(chan []peerdiscovery.Discovered, 1)

	go func() {
		discoveries := c.discoverReceivePeers()
		select {
		case discoveryResults <- discoveries:
		case <-routeCtx.Done():
		}
	}()

	publicPending := false
	for _, address := range publicAddresses {
		if normalizeRelayAddress(address) != "" {
			publicPending = true
			break
		}
	}
	if publicPending {
		go func() {
			timer := time.NewTimer(relayDiscoveryStagger)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-routeCtx.Done():
				return
			}
			result, err := c.connectReceiverPublicRelayControl(routeCtx, publicAddresses...)
			attempt := receiverRelayAttempt{result: result, err: err}
			select {
			case attempts <- attempt:
			case <-routeCtx.Done():
				if result.connection != nil {
					result.connection.Close()
				}
			}
		}()
	}

	discoveryPending := true
	localPending := false
	var failures []error
	for discoveryPending || publicPending || localPending {
		select {
		case results := <-discoveryResults:
			discoveryPending = false
			addresses := discoveredRelayAddresses(results)
			if len(addresses) == 0 {
				continue
			}
			localPending = true
			go func() {
				result, err := c.connectLocalRelayControlContext(routeCtx, addresses...)
				attempt := receiverRelayAttempt{result: result, local: true, err: err}
				select {
				case attempts <- attempt:
				case <-routeCtx.Done():
					if result.connection != nil {
						result.connection.Close()
					}
				}
			}()
		case attempt := <-attempts:
			if attempt.local {
				localPending = false
			} else {
				publicPending = false
			}
			if attempt.err != nil {
				failures = append(failures, attempt.err)
				continue
			}
			if !attempt.local && localPending {
				select {
				case localAttempt := <-attempts:
					if localAttempt.local {
						localPending = false
						if localAttempt.err == nil {
							attempt.result.connection.Close()
							return localAttempt.result, true, nil
						}
						failures = append(failures, localAttempt.err)
					} else if localAttempt.result.connection != nil {
						localAttempt.result.connection.Close()
					}
				default:
				}
			}
			return attempt.result, attempt.local, nil
		case <-routeCtx.Done():
			return relayControlResult{}, false, routeCtx.Err()
		}
	}
	if len(failures) == 0 {
		failures = append(failures, errors.New("found no relay addresses"))
	}
	return relayControlResult{}, false, errors.Join(failures...)
}
