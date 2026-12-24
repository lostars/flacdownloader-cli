package netenv

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

const (
	resNSendPrefix   = "resnsend 0 0 "
	maxStatusLineLen = 256
	minDNSMessageLen = 12
	maxDNSMessageLen = 65535
)

// dnsProxyConn adapts Go's TCP/stream DNS wire protocol (2-byte big-endian length
// prefix + DNS message) to Android netd/DnsResolver's dnsproxyd resnsend protocol.
//
// It intentionally embeds net.Conn rather than *net.UnixConn so that it does not
// implement net.PacketConn, which makes Go's standard net.Resolver use
// dnsStreamRoundTrip.
type dnsProxyConn struct {
	net.Conn
	br   *bufio.Reader
	wbuf []byte
	rbuf bytes.Buffer
}

func newDNSProxyConn(c net.Conn) *dnsProxyConn {
	return &dnsProxyConn{
		Conn: c,
		br:   bufio.NewReaderSize(c, 512),
	}
}

func (c *dnsProxyConn) Write(p []byte) (int, error) {
	c.wbuf = append(c.wbuf, p...)
	for len(c.wbuf) >= 2 {
		qlen := int(binary.BigEndian.Uint16(c.wbuf[:2]))
		if qlen == 0 {
			c.wbuf = c.wbuf[:0]
			return 0, errors.New("dnsproxyd: empty DNS query")
		}
		if len(c.wbuf) < 2+qlen {
			break
		}
		query := c.wbuf[2 : 2+qlen]
		ans, err := c.exchangeResNSend(query)
		remaining := len(c.wbuf) - (2 + qlen)
		if remaining == 0 {
			c.wbuf = c.wbuf[:0]
		} else {
			copy(c.wbuf, c.wbuf[2+qlen:])
			c.wbuf = c.wbuf[:remaining]
		}
		if err != nil {
			return 0, err
		}

		var hdr [2]byte
		binary.BigEndian.PutUint16(hdr[:], uint16(len(ans)))
		c.rbuf.Write(hdr[:])
		c.rbuf.Write(ans)
	}
	return len(p), nil
}

func (c *dnsProxyConn) Read(p []byte) (int, error) {
	if c.rbuf.Len() == 0 {
		return 0, io.EOF
	}
	return c.rbuf.Read(p)
}

func (c *dnsProxyConn) exchangeResNSend(query []byte) ([]byte, error) {
	// Android 10+ DnsResolver protocol: "resnsend <netId=0> <flags=0> <base64(query)>\0"
	encodedLen := base64.StdEncoding.EncodedLen(len(query))
	cmd := make([]byte, len(resNSendPrefix)+encodedLen+1)
	copy(cmd, resNSendPrefix)
	base64.StdEncoding.Encode(cmd[len(resNSendPrefix):], query)
	cmd[len(cmd)-1] = 0
	if _, err := c.Conn.Write(cmd); err != nil {
		return nil, err
	}

	// Read the first 4 bytes to distinguish raw binary responses from ASCII status prefixes.
	var hdr [4]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		return nil, fmt.Errorf("dnsproxyd read header: %w", err)
	}

	var rcode int32
	switch {
	case hdr[0] == '2' && hdr[1] == '2' && hdr[2] == '2':
		// Compatibility with implementations prefixing "222\0" or "222 <msg>\0".
		if hdr[3] != 0 {
			if err := discardUntilNull(c.br, maxStatusLineLen); err != nil {
				return nil, fmt.Errorf("dnsproxyd read status: %w", err)
			}
		}
		if err := binary.Read(c.br, binary.BigEndian, &rcode); err != nil {
			return nil, fmt.Errorf("dnsproxyd read rcode: %w", err)
		}

	case (hdr[0] == '4' || hdr[0] == '5') && isASCIIDigit(hdr[1]) && isASCIIDigit(hdr[2]):
		msg := readNullTerminated(c.br, hdr[:], maxStatusLineLen)
		return nil, fmt.Errorf("dnsproxyd server error: %s", strings.TrimRight(msg, "\x00\r\n "))

	default:
		// Standard AOSP resnsend: no "222" prefix; first 4 bytes are big-endian int32 rcode.
		rcode = int32(binary.BigEndian.Uint32(hdr[:]))
	}

	if rcode < 0 {
		return nil, fmt.Errorf("dnsproxyd errno: %d (raw=%x)", -rcode, hdr)
	}
	if rcode > 4095 {
		return nil, fmt.Errorf("dnsproxyd unexpected header: %q (hex=%x)", hdr, hdr)
	}

	// Read 4-byte big-endian response length; negative values represent -errno.
	var ansLen int32
	if err := binary.Read(c.br, binary.BigEndian, &ansLen); err != nil {
		return nil, fmt.Errorf("dnsproxyd read length (rcode=%d): %w", rcode, err)
	}
	if ansLen < 0 {
		return nil, fmt.Errorf("dnsproxyd resnsend failed: errno=%d (rcode=%d)", -ansLen, rcode)
	}
	if ansLen < minDNSMessageLen || ansLen > maxDNSMessageLen {
		return nil, fmt.Errorf("dnsproxyd invalid answer length: %d (rcode=%d)", ansLen, rcode)
	}

	ans := make([]byte, ansLen)
	if _, err := io.ReadFull(c.br, ans); err != nil {
		return nil, fmt.Errorf("dnsproxyd read answer: %w", err)
	}
	return ans, nil
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func discardUntilNull(r *bufio.Reader, limit int) error {
	for range limit {
		b, err := r.ReadByte()
		if err != nil {
			return err
		}
		if b == 0 {
			return nil
		}
	}
	return fmt.Errorf("status line exceeds %d bytes", limit)
}

func readNullTerminated(r *bufio.Reader, prefix []byte, limit int) string {
	if before, _, ok := bytes.Cut(prefix, []byte{0}); ok {
		return string(before)
	}
	var buf bytes.Buffer
	buf.Write(prefix)
	for range limit {
		b, err := r.ReadByte()
		if err != nil || b == 0 {
			break
		}
		buf.WriteByte(b)
	}
	return buf.String()
}
