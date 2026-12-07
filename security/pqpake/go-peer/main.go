// Command go-peer adapts the published Go API to JSON lines for reference tests.
// It is not part of croc's transfer protocol or a server.
package main

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/schollz/pqpake"
	"os"
)

type request struct {
	ID       int          `json:"id"`
	Op       string       `json:"op"`
	Suite    pqpake.Suite `json:"suite"`
	Password string       `json:"password"`
	Public   string       `json:"public"`
	Secret   string       `json:"secret"`
	Message  string       `json:"message"`
	Handle   int          `json:"handle"`
}
type response struct {
	ID         int    `json:"id"`
	Handle     int    `json:"handle,omitempty"`
	Message    string `json:"message,omitempty"`
	Key        string `json:"key,omitempty"`
	Transcript string `json:"transcript,omitempty"`
	Error      string `json:"error,omitempty"`
}

func code(err error) string {
	for _, entry := range []struct {
		e    error
		code string
	}{{pqpake.ErrSuite, "ERR_SUITE"}, {pqpake.ErrMessage, "ERR_MESSAGE"}, {pqpake.ErrPoint, "ERR_POINT"}, {pqpake.ErrContext, "ERR_CONTEXT"}, {pqpake.ErrState, "ERR_STATE"}} {
		if errors.Is(err, entry.e) {
			return entry.code
		}
	}
	return err.Error()
}
func main() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	encoder := json.NewEncoder(os.Stdout)
	initiators := map[int]*pqpake.Initiator{}
	responders := map[int]*pqpake.Responder{}
	next := 0
	defer func() {
		for _, i := range initiators {
			i.Destroy()
		}
		for _, r := range responders {
			r.Destroy()
		}
	}()
	handle := func(q request) (out response) {
		out.ID = q.ID
		p, e := hex.DecodeString(q.Password)
		if e != nil {
			out.Error = "ERR_INPUT"
			return
		}
		defer clear(p)
		pub, e := hex.DecodeString(q.Public)
		if e != nil {
			out.Error = "ERR_INPUT"
			return
		}
		sec, e := hex.DecodeString(q.Secret)
		if e != nil {
			out.Error = "ERR_INPUT"
			return
		}
		defer clear(sec)
		msg, e := hex.DecodeString(q.Message)
		if e != nil {
			out.Error = "ERR_INPUT"
			return
		}
		if (q.Op == "start" || q.Op == "respond") && len(initiators)+len(responders) >= 128 {
			out.Error = "too many live test states"
			return
		}
		var result pqpake.Result
		switch q.Op {
		case "start":
			var i *pqpake.Initiator
			i, msg, e = q.Suite.Start(p, pub, sec)
			if e == nil {
				next++
				initiators[next] = i
				out.Handle = next
				out.Message = hex.EncodeToString(msg)
			}
		case "respond":
			var r *pqpake.Responder
			r, msg, e = q.Suite.Respond(p, pub, sec, msg)
			if e == nil {
				next++
				responders[next] = r
				out.Handle = next
				out.Message = hex.EncodeToString(msg)
			}
		case "finish-initiator":
			i, ok := initiators[q.Handle]
			if !ok {
				e = pqpake.ErrState
				break
			}
			delete(initiators, q.Handle)
			defer i.Destroy()
			result, msg, e = i.Finish(msg)
			if e == nil {
				out.Message = hex.EncodeToString(msg)
				out.Key = hex.EncodeToString(result.Key[:])
				out.Transcript = hex.EncodeToString(result.TranscriptHash[:])
			}
		case "finish-responder":
			r, ok := responders[q.Handle]
			if !ok {
				e = pqpake.ErrState
				break
			}
			delete(responders, q.Handle)
			defer r.Destroy()
			result, e = r.Finish(msg)
			if e == nil {
				out.Key = hex.EncodeToString(result.Key[:])
				out.Transcript = hex.EncodeToString(result.TranscriptHash[:])
			}
		case "destroy":
			if i := initiators[q.Handle]; i != nil {
				i.Destroy()
				delete(initiators, q.Handle)
			}
			if r := responders[q.Handle]; r != nil {
				r.Destroy()
				delete(responders, q.Handle)
			}
		default:
			e = fmt.Errorf("unknown test operation")
		}
		if e != nil {
			out.Error = code(e)
		}
		return
	}
	for scanner.Scan() {
		var q request
		if e := json.Unmarshal(scanner.Bytes(), &q); e != nil {
			encoder.Encode(response{Error: "invalid JSON"})
			continue
		}
		if e := encoder.Encode(handle(q)); e != nil {
			fmt.Fprintln(os.Stderr, e)
			os.Exit(1)
		}
	}
	if e := scanner.Err(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
