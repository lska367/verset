package gitgw

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/verset-dev/verset/internal/vcs/jjengine"
)

const (
	// maxPktLinePayload is the maximum payload size in Git pkt-line framing (65520 - 4).
	maxPktLinePayload = 65516

	// streamCopyBufSize is the bounded 32 KiB buffer required for Smart HTTP and SSH streaming pipes.
	streamCopyBufSize = 32 * 1024
)

var (
	errInvalidPktLineLength = errors.New("gitgw: invalid pkt-line length")
	errUnexpectedDelimPkt   = errors.New("gitgw: unexpected special pkt-line")
)

// ReadPacket reads a single Git pkt-line frame from r.
// A "0000" flush packet returns (nil, true, nil).
func ReadPacket(r io.Reader) (data []byte, isFlush bool, err error) {
	var lenHdr [4]byte
	if _, err := io.ReadFull(r, lenHdr[:]); err != nil {
		return nil, false, err
	}

	rawLen, err := parsePktLength(lenHdr)
	if err != nil {
		return nil, false, err
	}

	switch rawLen {
	case 0:
		return nil, true, nil
	case 1, 2, 3:
		return nil, false, fmt.Errorf("%w: code %04x", errUnexpectedDelimPkt, rawLen)
	}

	payloadLen := rawLen - 4
	if payloadLen == 0 {
		return []byte{}, false, nil
	}
	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, false, err
	}
	return payload, false, nil
}

func parsePktLength(hdr [4]byte) (int, error) {
	var dst [2]byte
	if _, err := hex.Decode(dst[:], hdr[:]); err != nil {
		return 0, fmt.Errorf("%w %q: %v", errInvalidPktLineLength, string(hdr[:]), err)
	}
	length := (int(dst[0]) << 8) | int(dst[1])
	if length > maxPktLinePayload+4 {
		return 0, fmt.Errorf("%w: %d exceeds max %d", errInvalidPktLineLength, length, maxPktLinePayload+4)
	}
	return length, nil
}

// WritePacket writes a single Git pkt-line frame containing payload.
func WritePacket(w io.Writer, payload []byte) error {
	if len(payload) > maxPktLinePayload {
		return fmt.Errorf("%w: payload length %d exceeds max %d", errInvalidPktLineLength, len(payload), maxPktLinePayload)
	}
	frame := make([]byte, 4+len(payload))
	copy(frame[:4], fmt.Sprintf("%04x", len(payload)+4))
	copy(frame[4:], payload)
	_, err := w.Write(frame)
	return err
}

// WritePacketString writes a string as a Git pkt-line frame.
func WritePacketString(w io.Writer, s string) error {
	return WritePacket(w, []byte(s))
}

// WriteFlush writes a "0000" pkt-line flush packet.
func WriteFlush(w io.Writer) error {
	_, err := w.Write([]byte("0000"))
	return err
}

// WriteServiceAdvertisementPrefix writes the Smart HTTP "# service=<svc>\n0000" prelude.
func WriteServiceAdvertisementPrefix(w io.Writer, service string) error {
	if err := WritePacketString(w, "# service="+service+"\n"); err != nil {
		return err
	}
	return WriteFlush(w)
}

// ProcReceiveCaps represents capabilities advertised by git-receive-pack during proc-receive v1.
type ProcReceiveCaps struct {
	Version  string
	Features []string
}

// SupportsFeature reports whether a capability token (such as "push-options") was offered.
func (c ProcReceiveCaps) SupportsFeature(name string) bool {
	return slices.Contains(c.Features, name)
}

// ProcReceiveResult models a single ref result emitted back to git-receive-pack.
type ProcReceiveResult struct {
	OK          bool   `json:"ok"`
	OrigRef     string `json:"orig_ref"`
	NewRefName  string `json:"new_ref_name,omitempty"`
	OldOID      string `json:"old_oid,omitempty"`
	NewOID      string `json:"new_oid,omitempty"`
	ErrorReason string `json:"error_reason,omitempty"`
}

// ReadProcReceiveVersion reads the initial version/capabilities section sent by git-receive-pack.
func ReadProcReceiveVersion(r io.Reader) (ProcReceiveCaps, error) {
	var caps ProcReceiveCaps
	for {
		pkt, isFlush, err := ReadPacket(r)
		if err != nil {
			return caps, fmt.Errorf("gitgw: read proc-receive capabilities: %w", err)
		}
		if isFlush {
			break
		}
		trimmed := bytes.TrimRight(pkt, "\r\n")
		left, right, hasNul := bytes.Cut(trimmed, []byte{0})
		for _, tok := range strings.Fields(string(left)) {
			if strings.HasPrefix(tok, "version=") {
				caps.Version = strings.TrimPrefix(tok, "version=")
			}
		}
		if hasNul {
			caps.Features = append(caps.Features, strings.Fields(string(right))...)
		}
	}
	if caps.Version != "1" {
		return caps, fmt.Errorf("gitgw: unsupported proc-receive version %q (expected 1)", caps.Version)
	}
	return caps, nil
}

// NegotiateProcReceiveFeatures intersects git-receive-pack's capabilities with features handled by gitgw.
func NegotiateProcReceiveFeatures(client ProcReceiveCaps) []string {
	supported := []string{"atomic", "push-options", "quiet"}
	var out []string
	for _, feat := range supported {
		if client.SupportsFeature(feat) {
			out = append(out, feat)
		}
	}
	return out
}

// WriteProcReceiveVersion writes the server capability response + flush packet to git-receive-pack.
func WriteProcReceiveVersion(w io.Writer, features []string) error {
	var payload string
	if len(features) > 0 {
		payload = "version=1\x00" + strings.Join(features, " ") + "\n"
	} else {
		payload = "version=1\n"
	}
	if err := WritePacketString(w, payload); err != nil {
		return err
	}
	return WriteFlush(w)
}

// ReadProcReceiveCommands reads command pkt-lines and optional push-options pkt-lines from git-receive-pack.
func ReadProcReceiveCommands(r io.Reader, readPushOptions bool) ([]jjengine.RefUpdate, map[string]string, error) {
	var updates []jjengine.RefUpdate
	for {
		pkt, isFlush, err := ReadPacket(r)
		if err != nil {
			return nil, nil, fmt.Errorf("gitgw: read proc-receive command: %w", err)
		}
		if isFlush {
			break
		}
		line := strings.TrimRight(string(pkt), "\r\n")
		if line == "" {
			continue
		}
		upd, err := parseRefUpdateLine(line)
		if err != nil {
			return nil, nil, err
		}
		updates = append(updates, upd)
	}

	opts := make(map[string]string)
	if readPushOptions {
		for {
			pkt, isFlush, err := ReadPacket(r)
			if err != nil {
				return nil, nil, fmt.Errorf("gitgw: read proc-receive push option: %w", err)
			}
			if isFlush {
				break
			}
			parsePushOptionEntry(opts, strings.TrimRight(string(pkt), "\r\n"))
		}
	}
	return updates, opts, nil
}

// WriteProcReceiveResults emits `ok` / `option` / `ng` pkt-lines and trailing flush to git-receive-pack.
func WriteProcReceiveResults(w io.Writer, results []ProcReceiveResult) error {
	for _, res := range results {
		if !res.OK {
			reason := sanitizeOneLine(res.ErrorReason)
			if reason == "" {
				reason = "rejected by Verset policy"
			}
			if err := WritePacketString(w, fmt.Sprintf("ng %s %s\n", res.OrigRef, reason)); err != nil {
				return err
			}
			continue
		}

		if err := WritePacketString(w, fmt.Sprintf("ok %s\n", res.OrigRef)); err != nil {
			return err
		}
		if res.NewRefName != "" {
			if err := WritePacketString(w, fmt.Sprintf("option refname %s\n", res.NewRefName)); err != nil {
				return err
			}
		}
		if res.OldOID != "" {
			if err := WritePacketString(w, fmt.Sprintf("option old-oid %s\n", res.OldOID)); err != nil {
				return err
			}
		}
		if res.NewOID != "" {
			if err := WritePacketString(w, fmt.Sprintf("option new-oid %s\n", res.NewOID)); err != nil {
				return err
			}
		}
	}
	return WriteFlush(w)
}

func parseHookRefUpdates(r io.Reader) ([]jjengine.RefUpdate, error) {
	scanner := bufio.NewScanner(r)
	// Allow long ref names safely while preventing unbounded memory growth.
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	var updates []jjengine.RefUpdate
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		upd, err := parseRefUpdateLine(line)
		if err != nil {
			return nil, err
		}
		updates = append(updates, upd)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("gitgw: read hook ref updates: %w", err)
	}
	return updates, nil
}

func parseRefUpdateLine(line string) (jjengine.RefUpdate, error) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return jjengine.RefUpdate{}, fmt.Errorf("gitgw: malformed ref update line %q", line)
	}
	oldOID, newOID, refName := fields[0], fields[1], fields[2]
	if !isHexOID(oldOID) || !isHexOID(newOID) {
		return jjengine.RefUpdate{}, fmt.Errorf("gitgw: invalid object id in ref update %q", line)
	}
	if strings.ContainsAny(refName, "\r\n\x00") || refName == "" {
		return jjengine.RefUpdate{}, fmt.Errorf("gitgw: invalid ref name %q", refName)
	}
	return jjengine.RefUpdate{
		OldOID:  strings.ToLower(oldOID),
		NewOID:  strings.ToLower(newOID),
		RefName: refName,
	}, nil
}

func isHexOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseGitPushOptionsFromEnv(lookup func(string) string) map[string]string {
	opts := make(map[string]string)
	countRaw := strings.TrimSpace(lookup("GIT_PUSH_OPTION_COUNT"))
	if countRaw == "" {
		return opts
	}
	count, err := strconv.Atoi(countRaw)
	if err != nil || count <= 0 {
		return opts
	}
	if count > 256 {
		count = 256
	}
	for i := 0; i < count; i++ {
		val := lookup(fmt.Sprintf("GIT_PUSH_OPTION_%d", i))
		parsePushOptionEntry(opts, val)
	}
	return opts
}

func parsePushOptionEntry(opts map[string]string, raw string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return
	}
	k, v, hasEq := strings.Cut(raw, "=")
	key := strings.TrimSpace(k)
	if key == "" {
		return
	}
	val := ""
	if hasEq {
		val = strings.TrimSpace(v)
	}
	opts[key] = val
	if strings.HasPrefix(key, "verset.") {
		shortKey := strings.TrimPrefix(key, "verset.")
		if _, exists := opts[shortKey]; !exists {
			opts[shortKey] = val
		}
	}
}

func sanitizeOneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

func resolveExecHookBin(explicit string) string {
	if strings.TrimSpace(explicit) != "" {
		return explicit
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		if abs, absErr := filepath.Abs(exe); absErr == nil {
			return abs
		}
		return exe
	}
	return "verset"
}
