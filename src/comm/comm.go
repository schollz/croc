package comm

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/magisterquis/connectproxy"
	log "github.com/schollz/croc/v11/src/logger"
	"github.com/schollz/croc/v11/src/models"
	"github.com/schollz/croc/v11/src/utils"
	"golang.org/x/net/proxy"
)

var Socks5Proxy = ""
var HttpProxy = ""

var MAGIC_BYTES = []byte("croc")

const maxReadMessageSize = 64 * 1024 * 1024
const defaultTimeout = 3 * time.Hour

// ErrFirstByteTimeout indicates that the optional first-byte wait expired
// without consuming any part of a frame. The stream is safe to read again.
var ErrFirstByteTimeout = errors.New("timed out waiting for first frame byte")

// ErrMessageTooLarge indicates that a framed message exceeds the allocation
// limit accepted by croc peers.
var ErrMessageTooLarge = errors.New("message too large")

// Large resume requests can contain hundreds of thousands of missing chunk
// ranges. Keep the guard against malformed streams, but give legitimate large
// control messages enough time to arrive through a relay.
const messageBodyReadTimeout = 10 * time.Minute

// Comm is some basic TCP communication
type Comm struct {
	connection net.Conn
	writeMu    sync.Mutex
}

// ProxyURL selects SOCKS5 before HTTP and supplies a scheme for bare addresses.
// It returns nil when neither proxy is configured.
func ProxyURL(socks5, httpProxy string) (*url.URL, error) {
	address, scheme := socks5, "socks5://"
	if address == "" {
		address, scheme = httpProxy, "http://"
	}
	if address == "" {
		return nil, nil
	}
	if !strings.Contains(address, "://") {
		address = scheme + address
	}
	u, err := url.Parse(address)
	if err != nil {
		// Parse errors can contain the proxy credentials.
		return nil, errors.New("invalid proxy address")
	}
	return u, nil
}

// NewConnection gets a new comm to a tcp address
func NewConnection(address string, timelimit ...time.Duration) (c *Comm, err error) {
	return NewConnectionContext(context.Background(), address, timelimit...)
}

// NewConnectionContext gets a new comm to a TCP address and makes direct and
// proxy dials return promptly when ctx is canceled.
func NewConnectionContext(ctx context.Context, address string, timelimit ...time.Duration) (c *Comm, err error) {
	return newConnectionContext(ctx, address, Socks5Proxy, HttpProxy, timelimit...)
}

func newConnectionContext(ctx context.Context, address, socks5, httpProxy string, timelimit ...time.Duration) (c *Comm, err error) {
	if ctx == nil {
		return nil, errors.New("comm connection context is required")
	}
	tlimit := 30 * time.Second
	if len(timelimit) > 0 {
		tlimit = timelimit[0]
	}
	dialCtx := ctx
	cancel := func() {}
	if tlimit > 0 {
		dialCtx, cancel = context.WithTimeout(ctx, tlimit)
	}
	defer cancel()
	var connection net.Conn
	if (socks5 != "" || httpProxy != "") && !utils.IsLocalIP(address) {
		proxyURL, parseErr := ProxyURL(socks5, httpProxy)
		if parseErr != nil {
			return nil, parseErr
		}
		var dialer proxy.Dialer
		if socks5 != "" {
			dialer, err = proxy.FromURL(proxyURL, proxy.Direct)
		} else {
			dialer, err = connectproxy.New(proxyURL, proxy.Direct)
		}
		if err != nil {
			err = fmt.Errorf("proxy failed: %w", err)
			log.Debug(err)
			return
		}
		log.Debug("dialing with dialer.Dial")
		connection, err = dialProxyContext(dialCtx, dialer, "tcp", address)
	} else {
		log.Debugf("dialing to %s with timelimit %s", address, tlimit)
		var directAddress string
		directAddress, err = models.ResolveRelayAddress(dialCtx, address)
		if err == nil {
			connection, err = (&net.Dialer{}).DialContext(dialCtx, "tcp", directAddress)
		}
	}
	if err != nil {
		err = fmt.Errorf("comm.NewConnection failed: %w", err)
		log.Debug(err)
		return
	}
	c = New(connection)
	log.Debugf("connected to '%s'", address)
	return
}

type dialResult struct {
	connection net.Conn
	err        error
}

func dialProxyContext(ctx context.Context, dialer proxy.Dialer, network, address string) (net.Conn, error) {
	if contextDialer, ok := dialer.(proxy.ContextDialer); ok {
		connection, err := contextDialer.DialContext(ctx, network, address)
		if ctxErr := ctx.Err(); ctxErr != nil {
			if connection != nil {
				_ = connection.Close()
			}
			return nil, ctxErr
		}
		return connection, err
	}
	result := make(chan dialResult)
	go func() {
		connection, err := dialer.Dial(network, address)
		select {
		case result <- dialResult{connection: connection, err: err}:
		case <-ctx.Done():
			if connection != nil {
				_ = connection.Close()
			}
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case dialed := <-result:
		if err := ctx.Err(); err != nil {
			if dialed.connection != nil {
				_ = dialed.connection.Close()
			}
			return nil, err
		}
		return dialed.connection, dialed.err
	}
}

// New sets an initial deadline for both directions. Reads only update the
// read deadline. Long-lived connections clear the write deadline after setup.
func New(c net.Conn) *Comm {
	if err := c.SetDeadline(time.Now().Add(defaultTimeout)); err != nil {
		log.Warnf("error setting connection deadline: %v", err)
	}
	return &Comm{connection: c}
}

// Connection returns the net.Conn connection
func (c *Comm) Connection() net.Conn {
	return c.connection
}

// Close closes the connection
func (c *Comm) Close() {
	if err := c.connection.Close(); err != nil {
		if errors.Is(err, net.ErrClosed) {
			return
		}
		log.Warnf("error closing connection: %v", err)
	}
}

func (c *Comm) Write(b []byte) (n int, err error) {
	return c.writeWithLimit(b, maxReadMessageSize)
}

func (c *Comm) writeWithLimit(b []byte, maxMessageSize int) (n int, err error) {
	if err = validateMessageSize(len(b), maxMessageSize); err != nil {
		return 0, err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	var header [8]byte
	copy(header[:4], MAGIC_BYTES)
	binary.LittleEndian.PutUint32(header[4:], uint32(len(b)))
	buffers := net.Buffers{header[:], b}
	written, err := buffers.WriteTo(c.connection)
	if err != nil {
		err = fmt.Errorf("connection write failed: %w", err)
		return
	}
	n = int(written)
	if written != int64(len(header)+len(b)) {
		err = fmt.Errorf("wanted to write %d but wrote %d", len(header)+len(b), written)
		return
	}
	return
}

func validateMessageSize(size, maxMessageSize int) error {
	if size > maxMessageSize {
		return fmt.Errorf("%w: %d > %d", ErrMessageTooLarge, size, maxMessageSize)
	}
	return nil
}

func (c *Comm) Read() (buf []byte, numBytes int, bs []byte, err error) {
	buf, numBytes, err = c.readFrame(nil, time.Time{}, time.Now().Add(defaultTimeout), maxReadMessageSize)
	return
}

func (c *Comm) readFrame(dst []byte, firstByteDeadline, readDeadline time.Time, maxMessageSize int) (buf []byte, numBytes int, err error) {
	if maxMessageSize < 0 || uint64(maxMessageSize) > uint64(^uint32(0)) {
		return nil, 0, fmt.Errorf("invalid maximum message size %d", maxMessageSize)
	}

	var header [8]byte
	remaining := header[:]
	// Only split the header read when the caller has a shorter first-byte window.
	if !firstByteDeadline.IsZero() && (readDeadline.IsZero() || firstByteDeadline.Before(readDeadline)) {
		if err := c.connection.SetReadDeadline(firstByteDeadline); err != nil {
			return nil, 0, fmt.Errorf("error setting first byte deadline: %w", err)
		}
		if _, err := io.ReadFull(c.connection, header[:1]); err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return nil, 0, fmt.Errorf("%w: %w", ErrFirstByteTimeout, err)
			}
			return nil, 0, err
		}
		remaining = header[1:]
	}
	if err := c.connection.SetReadDeadline(readDeadline); err != nil {
		return nil, 0, fmt.Errorf("error setting read deadline: %w", err)
	}
	if _, err := io.ReadFull(c.connection, remaining); err != nil {
		log.Debugf("initial read error: %v", err)
		return nil, 0, err
	}
	if !bytes.Equal(header[:4], MAGIC_BYTES) {
		err = fmt.Errorf("initial bytes are not magic: %x", header[:4])
		return
	}

	numBytesUint32 := binary.LittleEndian.Uint32(header[4:])
	if numBytesUint32 > uint32(maxMessageSize) {
		err = fmt.Errorf("%w: %d > %d", ErrMessageTooLarge, numBytesUint32, maxMessageSize)
		log.Debug(err.Error())
		return
	}
	numBytes = int(numBytesUint32)

	// Shorten the reading deadline in case getting weird data, while still
	// allowing large resume-control messages to cross slower relays.
	bodyReadDeadline := time.Now().Add(messageBodyReadTimeout)
	if !readDeadline.IsZero() && readDeadline.Before(bodyReadDeadline) {
		bodyReadDeadline = readDeadline
	}
	if err = c.connection.SetReadDeadline(bodyReadDeadline); err != nil {
		err = fmt.Errorf("error setting message body read deadline: %w", err)
		return
	}
	if cap(dst) < numBytes {
		buf = make([]byte, numBytes)
	} else {
		buf = dst[:numBytes]
	}
	_, err = io.ReadFull(c.connection, buf)
	if err != nil {
		log.Debugf("consecutive read error: %v", err)
		return
	}
	return
}

// ReceiveWithHeaderTimeoutLimit applies fullDeadline to the entire frame.
// A shorter firstByteDeadline can return ErrFirstByteTimeout before the frame
// starts. Any timeout after that first byte is a failed frame read.
func (c *Comm) ReceiveWithHeaderTimeoutLimit(firstByteDeadline, fullDeadline time.Time, maxMessageSize int) (b []byte, err error) {
	b, _, err = c.readFrame(nil, firstByteDeadline, fullDeadline, maxMessageSize)
	return
}

// Send a message
func (c *Comm) Send(message []byte) (err error) {
	_, err = c.Write(message)
	return
}

// Receive a message
func (c *Comm) Receive() (b []byte, err error) {
	b, _, _, err = c.Read()
	return
}

// ReceiveInto receives a framed message, reusing dst when it has enough
// capacity. Callers must finish using the returned bytes before the next call.
func (c *Comm) ReceiveInto(dst []byte) (b []byte, err error) {
	b, _, err = c.readFrame(dst, time.Time{}, time.Now().Add(defaultTimeout), maxReadMessageSize)
	return
}

// ReceiveWithDeadline receives one framed message without allowing any part
// of the read to extend beyond the supplied absolute deadline.
func (c *Comm) ReceiveWithDeadline(deadline time.Time) (b []byte, err error) {
	return c.ReceiveWithDeadlineLimit(deadline, maxReadMessageSize)
}

// ReceiveWithDeadlineLimit receives one framed message without allowing any
// part of the read to extend beyond deadline or allocating more than maxSize
// bytes for the message body.
func (c *Comm) ReceiveWithDeadlineLimit(deadline time.Time, maxSize int) (b []byte, err error) {
	b, _, err = c.readFrame(nil, time.Time{}, deadline, maxSize)
	return
}
