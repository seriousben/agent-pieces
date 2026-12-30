package memgit

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// The pkt-line framing of git's wire protocol (gitprotocol-common(5)): four
// hex digits give the line's length, the four included, and the payload
// follows. "0000" is a flush. A server that answers a smart HTTP request
// speaks it on both sides.
const (
	// pktMax is the longest pkt-line git sends or accepts (LARGE_PACKET_MAX).
	pktMax = 65520
	// sidebandMax is the longest packet a client that asked for side-band
	// (not side-band-64k) accepts (DEFAULT_PACKET_MAX).
	sidebandMax = 1000
	pktFlush    = "0000"
)

// ErrMalformed reports a request that is not a well-formed receive-pack
// request, or a receive-pack answer that is not a status report.
var ErrMalformed = errors.New("malformed git request")

// appendPkt appends payload as one pkt-line.
func appendPkt(buf []byte, payload string) []byte {
	buf = fmt.Appendf(buf, "%04x", len(payload)+4)
	return append(buf, payload...)
}

// readPkt reads one pkt-line. A flush is flush=true with no payload. EOF
// before a line starts is io.EOF; anything cut short or out of range is
// ErrMalformed.
func readPkt(r io.Reader) (payload []byte, flush bool, err error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, false, io.EOF
		}
		return nil, false, fmt.Errorf("%w: a pkt-line length is cut short", ErrMalformed)
	}
	n, err := strconv.ParseUint(string(head[:]), 16, 16)
	if err != nil {
		return nil, false, fmt.Errorf("%w: pkt-line length %q is not hex", ErrMalformed, head[:])
	}
	switch {
	case n == 0:
		return nil, true, nil
	case n < 4 || n > pktMax:
		// 0001 and 0002 are protocol v2's delimiters, never part of a v0
		// push request.
		return nil, false, fmt.Errorf("%w: pkt-line length %d is out of range", ErrMalformed, n)
	}
	payload = make([]byte, n-4)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, false, fmt.Errorf("%w: a pkt-line is cut short", ErrMalformed)
	}
	return payload, false, nil
}

// RefUpdate is one command of a push: move Ref from Old to New. An all-zero
// Old creates the ref, and an all-zero New deletes it.
type RefUpdate struct {
	Old string
	New string
	Ref string
}

// IsDelete reports whether the update deletes its ref.
func (u RefUpdate) IsDelete() bool { return isZeroOID(u.New) }

// IsCreate reports whether the update expects the ref not to exist.
func (u RefUpdate) IsCreate() bool { return isZeroOID(u.Old) }

func isZeroOID(oid string) bool { return strings.Trim(oid, "0") == "" }

// ReceivePackRequest is the head of a push as receive-pack reads it: the
// command list, the capabilities the client asked for on its first line, and
// the pack that follows, unread.
type ReceivePackRequest struct {
	Updates      []RefUpdate
	Capabilities []string
	// Pack is the rest of the request after the command list's flush. Nothing
	// of it has been read.
	Pack io.Reader
}

// ReadReceivePackRequest reads a receive-pack request's command list up to
// its flush and leaves the pack in Pack. The first command carries the
// client's capabilities after a NUL. A shallow line, a push certificate, or
// any line that is not `<old-oid> <new-oid> <ref>` is ErrMalformed: the
// memory remote takes no push from a shallow clone and advertises no push
// certificate.
func ReadReceivePackRequest(r io.Reader) (*ReceivePackRequest, error) {
	req := &ReceivePackRequest{Pack: r}
	for first := true; ; first = false {
		payload, flush, err := readPkt(r)
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: the command list ends before its flush", ErrMalformed)
		}
		if err != nil {
			return nil, err
		}
		if flush {
			return req, nil
		}
		line := strings.TrimSuffix(string(payload), "\n")
		if command, caps, ok := strings.Cut(line, "\x00"); ok {
			if !first {
				return nil, fmt.Errorf("%w: capabilities after the first command", ErrMalformed)
			}
			line = command
			req.Capabilities = strings.Fields(caps)
		}
		update, err := parseRefUpdate(line)
		if err != nil {
			return nil, err
		}
		req.Updates = append(req.Updates, update)
	}
}

func parseRefUpdate(line string) (RefUpdate, error) {
	fields := strings.Split(line, " ")
	if len(fields) != 3 {
		return RefUpdate{}, fmt.Errorf("%w: %q is not a ref update", ErrMalformed, line)
	}
	u := RefUpdate{Old: fields[0], New: fields[1], Ref: fields[2]}
	if !isOID(u.Old) || !isOID(u.New) || len(u.Old) != len(u.New) {
		return RefUpdate{}, fmt.Errorf("%w: %q does not name two object ids", ErrMalformed, line)
	}
	if !strings.HasPrefix(u.Ref, "refs/") {
		return RefUpdate{}, fmt.Errorf("%w: %q does not name a ref", ErrMalformed, line)
	}
	return u, nil
}

// isOID accepts a lowercase SHA-1 or SHA-256 object id, as git writes one.
func isOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	if _, err := hex.DecodeString(s); err != nil {
		return false
	}
	return strings.ToLower(s) == s
}

// HasCapability reports whether the client asked for name.
func (q *ReceivePackRequest) HasCapability(name string) bool {
	for _, c := range q.Capabilities {
		if c == name {
			return true
		}
	}
	return false
}

// Sideband is the longest packet the client takes on its side band, or 0 when
// it asked for none and reads the status report bare.
func (q *ReceivePackRequest) Sideband() int {
	switch {
	case q.HasCapability("side-band-64k"):
		return pktMax
	case q.HasCapability("side-band"):
		return sidebandMax
	default:
		return 0
	}
}

// WantsReport reports whether the client asked for a status report, in
// either version. A v1 report answers both: a v2 reader takes its lines.
func (q *ReceivePackRequest) WantsReport() bool {
	return q.HasCapability("report-status") || q.HasCapability("report-status-v2")
}

// EncodeUpdates is a command list as receive-pack reads it: one pkt-line per
// update, the first carrying capabilities after a NUL, then a flush.
func EncodeUpdates(updates []RefUpdate, capabilities []string) []byte {
	var buf []byte
	for i, u := range updates {
		line := u.Old + " " + u.New + " " + u.Ref
		if i == 0 {
			line += "\x00" + strings.Join(capabilities, " ")
		}
		buf = appendPkt(buf, line)
	}
	return append(buf, pktFlush...)
}

// RefStatus is a status report's line for one ref. An empty Reason is `ok`;
// any other is `ng` with that reason.
type RefStatus struct {
	Ref    string
	Reason string
}

// Report is receive-pack's status report: whether the pack unpacked, and one
// line per ref.
type Report struct {
	// Unpack is "ok", or the unpack error.
	Unpack string
	Refs   []RefStatus
}

// ParseReport reads a bare (not side-band) report-status answer up to its
// flush. Report-status-v2 option lines are skipped.
func ParseReport(r io.Reader) (*Report, error) {
	payload, flush, err := readPkt(r)
	if err != nil || flush {
		return nil, fmt.Errorf("%w: the status report has no unpack line", ErrMalformed)
	}
	unpack, ok := strings.CutPrefix(strings.TrimSuffix(string(payload), "\n"), "unpack ")
	if !ok {
		return nil, fmt.Errorf("%w: the status report starts with %q", ErrMalformed, payload)
	}
	rep := &Report{Unpack: unpack}
	for {
		payload, flush, err := readPkt(r)
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: the status report ends before its flush", ErrMalformed)
		}
		if err != nil {
			return nil, err
		}
		if flush {
			return rep, nil
		}
		line := strings.TrimSuffix(string(payload), "\n")
		switch {
		case strings.HasPrefix(line, "ok "):
			rep.Refs = append(rep.Refs, RefStatus{Ref: strings.TrimPrefix(line, "ok ")})
		case strings.HasPrefix(line, "ng "):
			ref, reason, _ := strings.Cut(strings.TrimPrefix(line, "ng "), " ")
			if reason == "" {
				reason = "failed"
			}
			rep.Refs = append(rep.Refs, RefStatus{Ref: ref, Reason: reason})
		case strings.HasPrefix(line, "option "):
		default:
			return nil, fmt.Errorf("%w: the status report holds %q", ErrMalformed, line)
		}
	}
}

// Encode is the report as receive-pack sends it to a client that asked for
// sideband (0 for none, else the packet size Sideband returns): the report's
// pkt-lines and flush, carried in band 1 when there is a side band, and then
// the side band's own flush.
func (rep Report) Encode(sideband int) []byte {
	report := appendPkt(nil, "unpack "+oneLine(rep.Unpack)+"\n")
	for _, s := range rep.Refs {
		if s.Reason == "" {
			report = appendPkt(report, "ok "+s.Ref+"\n")
		} else {
			report = appendPkt(report, "ng "+s.Ref+" "+oneLine(s.Reason)+"\n")
		}
	}
	report = append(report, pktFlush...)
	if sideband == 0 {
		return report
	}
	var out bytes.Buffer
	chunk := sideband - 5
	for len(report) > 0 {
		n := min(chunk, len(report))
		fmt.Fprintf(&out, "%04x", n+5)
		out.WriteByte(1)
		out.Write(report[:n])
		report = report[n:]
	}
	out.WriteString(pktFlush)
	return out.Bytes()
}

// oneLine keeps a reason on its pkt-line.
func oneLine(s string) string {
	return strings.NewReplacer("\n", " ", "\r", " ").Replace(s)
}
