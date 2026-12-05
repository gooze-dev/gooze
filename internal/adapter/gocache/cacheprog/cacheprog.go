package cacheprog

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// The commands gooze's server knows.
const (
	cmdGet   = "get"
	cmdPut   = "put"
	cmdClose = "close"
)

// request and response are the messages of the GOCACHEPROG protocol, as
// cmd/go/internal/cacheprog defines them.
type request struct {
	ID       int64
	Command  string
	ActionID []byte `json:",omitempty"`
	OutputID []byte `json:",omitempty"`
	BodySize int64  `json:",omitempty"`
}

type response struct {
	ID            int64
	Err           string     `json:",omitempty"`
	KnownCommands []string   `json:",omitempty"`
	Miss          bool       `json:",omitempty"`
	OutputID      []byte     `json:",omitempty"`
	Size          int64      `json:",omitempty"`
	Time          *time.Time `json:",omitempty"`
	DiskPath      string     `json:",omitempty"`
}

// Serve answers the go command's GOCACHEPROG requests from in on out until
// in ends or a close request. Gets read layerDir, then shared; puts write to
// layerDir only.
func Serve(in io.Reader, out io.Writer, shared, layerDir string) error {
	r := bufio.NewReader(in)
	buf := bufio.NewWriter(out)
	enc := json.NewEncoder(buf)
	send := func(res response) error {
		return errors.Join(enc.Encode(res), buf.Flush())
	}

	if err := send(response{KnownCommands: []string{cmdGet, cmdPut, cmdClose}}); err != nil {
		return err
	}

	for {
		req, ok, err := readRequest(r)
		if err != nil || !ok {
			return err
		}

		res, err := answer(r, req, shared, Layer{Dir: layerDir})
		if err != nil {
			return err
		}

		if err := send(res); err != nil || req.Command == cmdClose {
			return err
		}
	}
}

// readRequest reads the next request, a JSON object on a line of its own as
// the go command writes it. It returns false at the end of the input.
func readRequest(r *bufio.Reader) (request, bool, error) {
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var req request

			return req, true, json.Unmarshal(line, &req)
		}

		if errors.Is(err, io.EOF) {
			return request{}, false, nil
		}

		if err != nil {
			return request{}, false, err
		}
	}
}

// readBody reads a put's body: a JSON string of base64 on a line of its own,
// as the go command writes it. It decodes the base64 itself, several times
// faster than encoding/json for the megabytes of a package archive.
func readBody(r *bufio.Reader, size int64) ([]byte, error) {
	var quoted []byte

	for {
		line, err := r.ReadBytes('\n')
		if quoted = bytes.TrimSpace(line); len(quoted) > 0 {
			break
		}

		if err != nil {
			return nil, err
		}
	}

	b64, opened := bytes.CutPrefix(quoted, []byte(`"`))
	b64, closed := bytes.CutSuffix(b64, []byte(`"`))

	if !opened || !closed {
		return nil, fmt.Errorf("put body is not a JSON string")
	}

	body := make([]byte, base64.StdEncoding.DecodedLen(len(b64)))

	n, err := base64.StdEncoding.Decode(body, b64)
	if err != nil {
		return nil, fmt.Errorf("put body: %w", err)
	}

	if int64(n) != size {
		return nil, fmt.Errorf("put body has %d bytes, not %d", n, size)
	}

	return body[:n], nil
}

// answer handles req. A put's body is the next line of r.
func answer(r *bufio.Reader, req request, shared string, l Layer) (response, error) {
	res := response{ID: req.ID}

	switch req.Command {
	case cmdGet:
		e, ok := l.get(req.ActionID)
		if !ok {
			e, ok = readEntry(shared, req.ActionID)
		}

		if !ok {
			res.Miss = true
			return res, nil
		}

		res.OutputID, res.Size, res.Time, res.DiskPath = e.outputID, e.size, &e.time, e.path
	case cmdPut:
		var body []byte
		// Equivalent: the go command never sends a negative size, so > 0 is != 0.
		if req.BodySize > 0 { //gooze:ignore comparison
			var err error
			if body, err = readBody(r, req.BodySize); err != nil {
				return res, err
			}
		}

		path, err := l.put(req.ActionID, req.OutputID, body, time.Now())
		if err != nil {
			res.Err = err.Error()
		}

		res.DiskPath = path
	case cmdClose:
	default:
		res.Err = fmt.Sprintf("unknown command %q", req.Command)
	}

	return res, nil
}
