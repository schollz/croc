// Command adversarial-relay is a loopback-only test proxy in front of a real
// croc relay. Relay admission and all endpoint cryptography remain unchanged.
// Never deploy this test tool as a relay.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/schollz/croc/v11/src/comm"
	"github.com/schollz/croc/v11/src/message"
)

type plan struct {
	Kind   string `json:"kind"`
	Target string `json:"target"`
}
type observation struct {
	Kind            string   `json:"kind"`
	Target          string   `json:"target"`
	Hit             bool     `json:"hit"`
	Frames          []string `json:"frames"`
	AfterPQVersions []int    `json:"afterPQVersions"`
}
type controller struct {
	sync.Mutex
	plan plan
	observation
	lastGood     map[string][]byte
	current      map[string][]byte
	held         []byte
	pq           bool
	confirmation int
	connections  map[net.Conn]bool
}

func (c *controller) forward(payload []byte) ([][]byte, error) {
	m, err := message.DecodeWithLimit(nil, payload, 65536)
	if err != nil || (m.Type != message.TypePAKE && m.Type != message.TypePAKEConfirm && m.Type != message.TypePAKESelect) {
		return [][]byte{payload}, nil
	}
	c.Lock()
	defer c.Unlock()
	target := fmt.Sprintf("pake:%d", m.Num)
	if m.Type == message.TypePAKEConfirm {
		c.confirmation++
		target = fmt.Sprintf("confirm:%d", c.confirmation)
	} else if m.Type == message.TypePAKESelect {
		target = "selection"
	} else if m.Version == 2 {
		target = "offer"
	}
	c.Frames = append(c.Frames, target)
	if c.pq {
		c.AfterPQVersions = append(c.AfterPQVersions, m.Version)
	}
	if m.Version == 3 {
		c.pq = true
	}
	if m.Type == message.TypePAKE && m.Version == 3 {
		c.current[target] = append([]byte(nil), payload...)
	}
	if c.plan.Kind == "reorder" && len(c.held) != 0 && target == "confirm:1" {
		held := c.held
		c.held = nil
		c.Hit = true
		return [][]byte{payload, held}, nil
	}
	if c.Hit || target != c.plan.Target {
		return [][]byte{payload}, nil
	}
	switch c.plan.Kind {
	case "none":
		return [][]byte{payload}, nil
	case "drop":
		c.Hit = true
		return nil, nil
	case "reorder":
		c.held = append([]byte(nil), payload...)
		return nil, nil
	case "duplicate":
		c.Hit = true
		return [][]byte{payload, payload}, nil
	case "replay":
		stale := c.lastGood[target]
		if len(stale) == 0 {
			return nil, fmt.Errorf("no successful session cached for %s", target)
		}
		c.Hit = true
		return [][]byte{stale}, nil
	case "payload":
		m.Bytes[len(m.Bytes)-1] ^= 1
	case "nonce":
		m.Bytes2[0] ^= 1
	case "features":
		m.Features = append(m.Features, "relay-tampered")
	case "suite":
		m.Message = "wrong-suite"
	case "version":
		m.Version = 2
	default:
		return nil, fmt.Errorf("unknown fault %q", c.plan.Kind)
	}
	c.Hit = true
	changed, err := message.Encode(nil, m)
	return [][]byte{changed}, err
}

func (c *controller) proxy(conn net.Conn, upstream string) {
	peer, err := net.DialTimeout("tcp", upstream, 5*time.Second)
	if err != nil {
		conn.Close()
		return
	}
	c.Lock()
	c.connections[conn] = true
	c.connections[peer] = true
	c.Unlock()
	defer func() {
		conn.Close()
		peer.Close()
		c.Lock()
		delete(c.connections, conn)
		delete(c.connections, peer)
		c.Unlock()
	}()
	a, b := comm.New(conn), comm.New(peer)
	done := make(chan struct{}, 2)
	copyFrames := func(dst, src *comm.Comm, mutate bool) {
		defer func() { done <- struct{}{} }()
		for {
			payload, err := src.ReceiveWithDeadlineLimit(time.Now().Add(2*time.Minute), 1<<20)
			if err != nil {
				return
			}
			frames := [][]byte{payload}
			if mutate {
				frames, err = c.forward(payload)
				if err != nil {
					log.Print(err)
					return
				}
			}
			for _, frame := range frames {
				if err = dst.Send(frame); err != nil {
					return
				}
			}
		}
	}
	go copyFrames(b, a, false)
	go copyFrames(a, b, true)
	<-done
	conn.Close()
	peer.Close()
	<-done
}

func main() {
	listen := flag.String("listen", "", "loopback proxy address")
	upstream := flag.String("upstream", "", "real relay control address")
	api := flag.String("api", "", "loopback test control address")
	flag.Parse()
	for _, a := range []string{*listen, *upstream, *api} {
		h, _, err := net.SplitHostPort(a)
		if err != nil || h != "127.0.0.1" {
			log.Fatal("test proxy requires explicit loopback addresses")
		}
	}
	c := &controller{lastGood: map[string][]byte{}, current: map[string][]byte{}, connections: map[net.Conn]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /arm", func(w http.ResponseWriter, r *http.Request) {
		var p plan
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&p); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		c.Lock()
		defer c.Unlock()
		c.plan = p
		c.observation = observation{Kind: p.Kind, Target: p.Target, Frames: []string{}, AfterPQVersions: []int{}}
		c.current = map[string][]byte{}
		c.held = nil
		c.pq = false
		c.confirmation = 0
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /cache", func(w http.ResponseWriter, r *http.Request) {
		c.Lock()
		defer c.Unlock()
		c.lastGood = c.current
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /close", func(w http.ResponseWriter, r *http.Request) {
		c.Lock()
		defer c.Unlock()
		for conn := range c.connections {
			conn.Close()
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		c.Lock()
		defer c.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(c.observation)
	})
	go func() { log.Fatal(http.ListenAndServe(*api, mux)) }()
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatal(err)
	}
	for {
		conn, err := l.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go c.proxy(conn, *upstream)
	}
}
