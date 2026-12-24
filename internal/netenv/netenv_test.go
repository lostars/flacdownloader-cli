package netenv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDNSProxyConnDoesNotImplementPacketConn(t *testing.T) {
	c1, c2 := net.Pipe()
	defer func() { _ = c1.Close() }()
	defer func() { _ = c2.Close() }()

	var conn net.Conn = newDNSProxyConn(c1)
	if _, ok := conn.(net.PacketConn); ok {
		t.Fatalf("dnsProxyConn must not implement net.PacketConn so net.Resolver uses dnsStreamRoundTrip")
	}
}

func frameDNS(msg []byte) []byte {
	out := make([]byte, 2+len(msg))
	binary.BigEndian.PutUint16(out[:2], uint16(len(msg)))
	copy(out[2:], msg)
	return out
}

func writeResNSendBinary(w io.Writer, prefix []byte, ansLen int32, ans []byte) error {
	if len(prefix) > 0 {
		if _, err := w.Write(prefix); err != nil {
			return err
		}
	}
	if err := binary.Write(w, binary.BigEndian, int32(0)); err != nil {
		return err
	}
	if err := binary.Write(w, binary.BigEndian, ansLen); err != nil {
		return err
	}
	if len(ans) > 0 {
		if _, err := w.Write(ans); err != nil {
			return err
		}
	}
	return nil
}

func readResNSendCommand(r io.Reader) ([]byte, error) {
	br := bufio.NewReader(r)
	line, err := br.ReadString(0)
	if err != nil {
		return nil, err
	}
	line = strings.TrimSuffix(line, "\x00")
	if !strings.HasPrefix(line, resNSendPrefix) {
		return nil, io.ErrUnexpectedEOF
	}
	return base64.StdEncoding.DecodeString(strings.TrimPrefix(line, resNSendPrefix))
}

func TestDNSProxyConnExchangeFormats(t *testing.T) {
	wantQuery := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
	wantAns := []byte{0x12, 0x34, 0x81, 0x80, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0xaa, 0xbb}

	cases := []struct {
		name   string
		prefix []byte
	}{
		{name: "raw AOSP binary", prefix: nil},
		{name: "222 NUL prefix", prefix: []byte("222\x00")},
		{name: "222 message prefix", prefix: []byte("222 Query result\x00")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() { _ = client.Close() }()
			defer func() { _ = server.Close() }()

			errCh := make(chan error, 1)
			go func() {
				gotQuery, err := readResNSendCommand(server)
				if err != nil {
					errCh <- err
					return
				}
				if !bytes.Equal(gotQuery, wantQuery) {
					errCh <- io.ErrShortWrite
					return
				}
				errCh <- writeResNSendBinary(server, tc.prefix, int32(len(wantAns)), wantAns)
			}()

			proxy := newDNSProxyConn(client)
			framed := frameDNS(wantQuery)
			// Write in fragmented chunks to verify wbuf reassembly.
			if _, err := proxy.Write(framed[:1]); err != nil {
				t.Fatalf("first write: %v", err)
			}
			if _, err := proxy.Write(framed[1:5]); err != nil {
				t.Fatalf("second write: %v", err)
			}
			if _, err := proxy.Write(framed[5:]); err != nil {
				t.Fatalf("final write: %v", err)
			}

			var lenBuf [2]byte
			if _, err := io.ReadFull(proxy, lenBuf[:]); err != nil {
				t.Fatalf("read response length: %v", err)
			}
			gotLen := int(binary.BigEndian.Uint16(lenBuf[:]))
			gotAns := make([]byte, gotLen)
			if _, err := io.ReadFull(proxy, gotAns); err != nil {
				t.Fatalf("read response body: %v", err)
			}
			if !bytes.Equal(gotAns, wantAns) {
				t.Fatalf("answer mismatch: got %x, want %x", gotAns, wantAns)
			}
			if err := <-errCh; err != nil {
				t.Fatalf("server error: %v", err)
			}
			// Buffer drained -> subsequent Read returns EOF.
			var extra [1]byte
			if n, err := proxy.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
				t.Fatalf("expected EOF on empty buffer, got n=%d err=%v", n, err)
			}
		})
	}
}

func TestDNSProxyConnErrors(t *testing.T) {
	query := []byte{0x12, 0x34, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}

	cases := []struct {
		name      string
		framed    []byte
		respond   func(w io.Writer)
		wantError string
	}{
		{
			name:      "empty DNS query",
			framed:    []byte{0, 0},
			wantError: "empty DNS query",
		},
		{
			name:   "server 500 error",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_, _ = w.Write([]byte("500 Invalid command\x00"))
			},
			wantError: "dnsproxyd server error: 500 Invalid command",
		},
		{
			name:   "server 401 short NUL error",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_, _ = w.Write([]byte("401\x00"))
			},
			wantError: "dnsproxyd server error: 401",
		},
		{
			name:   "negative raw rcode",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_ = binary.Write(w, binary.BigEndian, int32(-110))
			},
			wantError: "dnsproxyd errno: 110",
		},
		{
			name:   "negative rcode after 222 prefix",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_, _ = w.Write([]byte("222\x00"))
				_ = binary.Write(w, binary.BigEndian, int32(-111))
			},
			wantError: "dnsproxyd errno: 111",
		},
		{
			name:   "unexpected header",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_, _ = w.Write([]byte("WHAT"))
			},
			wantError: "dnsproxyd unexpected header",
		},
		{
			name:   "negative answer length",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_ = writeResNSendBinary(w, nil, -11, nil)
			},
			wantError: "dnsproxyd resnsend failed: errno=11",
		},
		{
			name:   "too short answer length",
			framed: frameDNS(query),
			respond: func(w io.Writer) {
				_ = writeResNSendBinary(w, nil, 4, nil)
			},
			wantError: "dnsproxyd invalid answer length: 4",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			client, server := net.Pipe()
			defer func() { _ = client.Close() }()
			defer func() { _ = server.Close() }()

			if tc.respond != nil {
				go func() {
					_, _ = readResNSendCommand(server)
					tc.respond(server)
				}()
			}

			proxy := newDNSProxyConn(client)
			_, err := proxy.Write(tc.framed)
			if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected error containing %q, got %v", tc.wantError, err)
			}
		})
	}
}

func TestDNSProxyConnWithNetResolver(t *testing.T) {
	// End-to-end test using Go's real net.Resolver over an in-memory mock dnsproxyd.
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			client, server := net.Pipe()
			go func() {
				defer func() { _ = server.Close() }()
				query, err := readResNSendCommand(server)
				if err != nil || len(query) < 12 {
					return
				}
				// Find end of QNAME to extract QTYPE (A=1 vs AAAA=28).
				pos := 12
				for pos < len(query) && query[pos] != 0 {
					pos += int(query[pos]) + 1
				}
				if pos+5 > len(query) {
					return
				}
				qEnd := pos + 5
				qtype := binary.BigEndian.Uint16(query[pos+1 : pos+3])

				var ans bytes.Buffer
				// Header: copy ID, set QR=1 RD=1 RA=1, QDCOUNT=1, ANCOUNT=1 (for A) or 0 (for AAAA).
				ans.Write(query[:2])
				ans.Write([]byte{0x81, 0x80, 0x00, 0x01})
				if qtype == 1 {
					ans.Write([]byte{0x00, 0x01, 0x00, 0x00, 0x00, 0x00})
				} else {
					ans.Write([]byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
				}
				// Question section verbatim.
				ans.Write(query[12:qEnd])
				if qtype == 1 {
					// Answer: pointer to offset 12 (0xc00c), TYPE=A, CLASS=IN, TTL=60, RDLEN=4, 93.184.216.34
					ans.Write([]byte{0xc0, 0x0c, 0x00, 0x01, 0x00, 0x01, 0x00, 0x00, 0x00, 0x3c, 0x00, 0x04, 93, 184, 216, 34})
				}
				_ = writeResNSendBinary(server, nil, int32(ans.Len()), ans.Bytes())
			}()
			return newDNSProxyConn(client), nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	addrs, err := resolver.LookupHost(ctx, "example.com")
	if err != nil {
		t.Fatalf("LookupHost failed: %v", err)
	}
	if len(addrs) != 1 || addrs[0] != "93.184.216.34" {
		t.Fatalf("unexpected LookupHost result: %v", addrs)
	}
}

func TestResolveAndroidCerts(t *testing.T) {
	mapEnv := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	setCheck := func(paths ...string) func(string) bool {
		set := make(map[string]bool, len(paths))
		for _, p := range paths {
			set[p] = true
		}
		return func(p string) bool { return set[p] }
	}

	t.Run("respects existing SSL_CERT_FILE", func(t *testing.T) {
		got := resolveAndroidCerts(true,
			mapEnv(map[string]string{"SSL_CERT_FILE": "/custom/ca.pem"}),
			setCheck(termuxDefaultCertFile),
			setCheck(androidAPEXCertDir),
		)
		if got.key != "" {
			t.Fatalf("expected no override when SSL_CERT_FILE is set, got %+v", got)
		}
	})

	t.Run("prefers Termux PREFIX bundle", func(t *testing.T) {
		prefix := "/custom/com.termux/usr"
		want := filepath.Join(prefix, "etc", "tls", "cert.pem")
		got := resolveAndroidCerts(false,
			mapEnv(map[string]string{"PREFIX": prefix, "TERMUX_VERSION": "0.118"}),
			setCheck(want, termuxDefaultCertFile),
			setCheck(androidAPEXCertDir),
		)
		if got.key != "SSL_CERT_FILE" || got.value != want {
			t.Fatalf("got %+v, want SSL_CERT_FILE=%s", got, want)
		}
	})

	t.Run("ignores non-Termux PREFIX on desktop Linux", func(t *testing.T) {
		got := resolveAndroidCerts(false,
			mapEnv(map[string]string{"PREFIX": "/usr/local"}),
			setCheck("/usr/local/etc/tls/cert.pem"),
			setCheck(),
		)
		if got.key != "" {
			t.Fatalf("expected no override for non-Termux PREFIX on standard Linux, got %+v", got)
		}
	})

	t.Run("falls back to Android APEX plus user CA dir", func(t *testing.T) {
		got := resolveAndroidCerts(true,
			mapEnv(nil),
			setCheck(),
			setCheck(androidAPEXCertDir, androidSystemCertDir, androidUserCertDir),
		)
		want := androidAPEXCertDir + string(os.PathListSeparator) + androidUserCertDir
		if got.key != "SSL_CERT_DIR" || got.value != want {
			t.Fatalf("got %+v, want SSL_CERT_DIR=%s", got, want)
		}
	})

	t.Run("falls back to legacy Android system CA dir", func(t *testing.T) {
		got := resolveAndroidCerts(true,
			mapEnv(nil),
			setCheck(),
			setCheck(androidSystemCertDir),
		)
		if got.key != "SSL_CERT_DIR" || got.value != androidSystemCertDir {
			t.Fatalf("got %+v, want SSL_CERT_DIR=%s", got, androidSystemCertDir)
		}
	})
}
