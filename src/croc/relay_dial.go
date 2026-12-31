package croc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/tcp"
	"github.com/schollz/croc/v11/src/utils"
	"github.com/schollz/peerdiscovery"
)

const (
	relayHappyEyeballsDelay = 50 * time.Millisecond
	relayDiscoveryStagger   = 75 * time.Millisecond
	// The primary gets one probe read window plus setup time. This is a
	// total budget for dialing, relay admission and both peer responses.
	firstRelayCandidateTimeout    = localProbeReadTimeout + time.Second
	fallbackRelayCandidateTimeout = 3 * time.Second
	localControlDialTimeout       = time.Second
	localCandidateProbeBudget     = 3 * time.Second
	localDataPortProbeTimeout     = 1500 * time.Millisecond
	maxConcurrentRelayCandidates  = 8
)

var relayControlHandshakeTimeout = 12 * time.Second

func relayCandidateTimeout(index int) time.Duration {
	if index == 0 {
		// Give the code-selected relay time for relay authentication and
		// the peer's authenticated probe on high-latency connections.
		return firstRelayCandidateTimeout
	}
	return fallbackRelayCandidateTimeout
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
			log.Debugf("sender authentication on relay candidate %d failed", i)
		} else {
			log.Debugf("relay control candidate %d failed", i)
		}
		cancel()
		if ctx.Err() != nil {
			return relayControlResult{}, ctx.Err()
		}
		failures = append(failures, fmt.Errorf("%s: %w", address, err))
	}
	return relayControlResult{}, fmt.Errorf("could not authenticate a sender on the known relays: %w", errors.Join(failures...))
}

type receiverRelayAttempt struct {
	result relayControlResult
	local  bool
	err    error
}

// A raw TCP race finishes at connect. Local candidates also authenticate and
// probe their data ports in parallel, but only the coordinator may join a room.
type relayRace struct {
	// A sender advertises one control port for all its interface IPs.
	// Discovered and public addresses already include the port.
	port    string
	stagger time.Duration
	dial    func(context.Context, string) (*comm.Comm, error)
	prepare func(context.Context, *relayControlResult) (join func() error, err error)
}

type relayCandidate struct {
	route     relayControlResult
	join      func() error
	stopClose func() bool
	err       error
}

func (r relayRace) start(ctx context.Context, address string, results chan<- relayCandidate) {
	conn, err := r.dial(ctx, address)
	candidate := relayCandidate{route: relayControlResult{address: address, connection: conn}}
	if err != nil {
		candidate.err = fmt.Errorf("relay control dial: %w", err)
	} else {
		// Keep the socket tied to the race through preparation, handoff and
		// room admission. Canceling the race closes every socket except the winner.
		candidate.stopClose = context.AfterFunc(ctx, conn.Close)
		if r.prepare != nil {
			candidate.join, candidate.err = r.prepare(ctx, &candidate.route)
		}
	}
	select {
	case results <- candidate:
	case <-ctx.Done():
	}
}

func (r relayRace) run(ctx context.Context, addresses []string) (relayControlResult, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan relayCandidate)
	seen := make(map[string]bool)
	var failures []error
	var next <-chan time.Time
	active := 0
	for len(addresses) > 0 || active > 0 {
		if err := ctx.Err(); err != nil {
			return relayControlResult{}, err
		}
		// Normalize lazily so large peer lists cannot allocate a goroutine
		// and timer per address or delay cancellation before the first dial.
		if len(addresses) > 0 && active < maxConcurrentRelayCandidates && next == nil {
			address := strings.TrimSpace(addresses[0])
			addresses = addresses[1:]
			if address == "" {
				continue
			}
			if r.port != "" {
				address = net.JoinHostPort(address, r.port)
			}
			address = normalizeRelayAddress(address)
			if seen[address] {
				continue
			}
			seen[address] = true
			active++
			go r.start(ctx, address, results)
			if len(addresses) > 0 && r.stagger > 0 {
				next = time.After(r.stagger)
			}
			continue
		}
		select {
		case <-ctx.Done():
			return relayControlResult{}, ctx.Err()
		case <-next:
			next = nil
		case candidate := <-results:
			active--
			if err := ctx.Err(); err != nil {
				return relayControlResult{}, err
			}
			if candidate.err == nil && candidate.join != nil {
				candidate.err = candidate.join()
			}
			if candidate.stopClose != nil {
				candidate.stopClose()
			}
			ctxErr := ctx.Err()
			if ctxErr == nil && candidate.err == nil {
				return candidate.route, nil
			}
			if candidate.route.connection != nil {
				candidate.route.connection.Close()
			}
			if ctxErr != nil {
				return relayControlResult{}, ctxErr
			}
			failures = append(failures, fmt.Errorf("%s: %w", candidate.route.address, candidate.err))
		}
	}
	if len(failures) == 0 {
		return relayControlResult{}, errors.New("found no addresses to connect")
	}
	return relayControlResult{}, errors.Join(failures...)
}

func relayDialer(timeout time.Duration) func(context.Context, string) (*comm.Comm, error) {
	return func(ctx context.Context, address string) (*comm.Comm, error) {
		return comm.NewConnectionContext(ctx, address, timeout)
	}
}

func (c *Client) connectRelayControl(addresses ...string) (relayControlResult, error) {
	ctx := context.Background()
	if c != nil && c.stop != nil && c.stop.ctx != nil {
		ctx = c.stop.ctx
	}
	return c.connectRelayControlContext(ctx, addresses...)
}

func handshakeRelayControlContext(ctx context.Context, connection *comm.Comm, password, room string) (banner, externalIP, capability string, err error) {
	handshakeCtx, cancelHandshake := context.WithTimeout(ctx, relayControlHandshakeTimeout)
	defer cancelHandshake()
	stopClose := context.AfterFunc(handshakeCtx, connection.Close)
	banner, externalIP, capability, err = tcp.HandshakeTCPServerCapability(connection, password, room)
	closeStopped := stopClose()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", "", "", ctxErr
	}
	if handshakeErr := handshakeCtx.Err(); handshakeErr != nil {
		return "", "", "", fmt.Errorf("relay control handshake timed out: %w", handshakeErr)
	}
	if err != nil {
		return "", "", "", err
	}
	if !closeStopped {
		return "", "", "", context.Canceled
	}
	return banner, externalIP, capability, nil
}

func (c *Client) connectRelayControlContext(ctx context.Context, addresses ...string) (relayControlResult, error) {
	race := relayRace{stagger: relayHappyEyeballsDelay, dial: relayDialer(5 * time.Second)}
	route, err := race.run(ctx, addresses)
	if err != nil {
		return relayControlResult{}, err
	}
	connection := route.connection
	banner, externalIP, capability, err := handshakeRelayControlContext(ctx, connection, c.Options.RelayPassword, c.Options.RoomName)
	if err != nil {
		connection.Close()
		return relayControlResult{}, err
	}
	route.banner, route.externalIP, route.capability = banner, externalIP, capability
	return route, nil
}

// Only the first tcp.MaxRelayDataPorts rooms can carry chunks. Parse exactly the
// same port list for reachability probes, transfers and reconnects.
func relayDataPorts(banner string) ([]string, error) {
	ports := strings.SplitN(banner, ",", tcp.MaxRelayDataPorts+1)
	ports = ports[:min(len(ports), tcp.MaxRelayDataPorts)]
	for i, raw := range ports {
		port := strings.TrimSpace(raw)
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("invalid relay data port at index %d", i)
		}
		ports[i] = port
	}
	return ports, nil
}

func probeRelayDataPorts(ctx context.Context, address, banner string, dial func(context.Context, string) error) error {
	ports, err := relayDataPorts(banner)
	if err != nil {
		return err
	}
	// Validate all candidates before room admission. Only probe local unicast IPs.
	if !utils.IsLocalUnicastIP(address) {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, localDataPortProbeTimeout)
	defer cancel()
	results := make(chan error, len(ports))
	for _, port := range ports {
		if err := ctx.Err(); err != nil {
			return err
		}
		go func() { results <- dial(ctx, net.JoinHostPort(host, port)) }()
	}
	for range ports {
		select {
		case err := <-results:
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return ctx.Err()
}

func dialLocalRelayDataPort(ctx context.Context, address string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err == nil {
		conn.Close()
	}
	return err
}

func (c *Client) prepareLocalRelay(ctx context.Context, route *relayControlResult) (func() error, error) {
	banner, ip, capability, join, err := tcp.HandshakeTCPServerBeforeRoom(route.connection, c.Options.RelayPassword)
	if err != nil {
		return nil, fmt.Errorf("local relay authentication: %w", err)
	}
	if err := probeRelayDataPorts(ctx, route.address, banner, dialLocalRelayDataPort); err != nil {
		return nil, fmt.Errorf("local relay data port probe: %w", err)
	}
	route.banner, route.externalIP, route.capability = banner, ip, capability
	return func() error { return join(c.Options.RoomName) }, nil
}

func (c *Client) connectLocalRelayControlContext(ctx context.Context, port string, addresses ...string) (relayControlResult, error) {
	ctx, cancel := context.WithTimeout(ctx, localCandidateProbeBudget)
	defer cancel()
	race := relayRace{
		port:    port,
		stagger: relayHappyEyeballsDelay,
		dial:    relayDialer(localControlDialTimeout),
		prepare: c.prepareLocalRelay,
	}
	return race.run(ctx, addresses)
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
// dial. Each route serializes room admission and closes losing sockets.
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
				result, err := c.connectLocalRelayControlContext(routeCtx, "", addresses...)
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
				log.Debugf("relay route failed: %v", c.redactError(attempt.err))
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
