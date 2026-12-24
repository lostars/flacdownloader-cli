//go:build linux

// Package netenv configures OS-specific networking compatibility for static
// CGO_ENABLED=0 binaries (currently Android/Termux DNS via dnsproxyd and CA roots).
// Note: Go's linux build tag matches both GOOS=linux and GOOS=android.
package netenv

import (
	"context"
	"net"
	"os"
	"sync"
	"time"
)

const (
	dnsProxySocket       = "/dev/socket/dnsproxyd"
	dnsProxyProbeTimeout = 200 * time.Millisecond
)

var initOnce sync.Once

// Init detects Android/Termux runtime environments and configures Go's default
// DNS resolver and TLS root certificate lookup accordingly. It is safe to call
// multiple times and should be called before creating HTTP clients or issuing
// network requests.
func Init() {
	initOnce.Do(initAndroid)
}

func initAndroid() {
	hasDNSProxy := probeDNSProxy(dnsProxySocket)
	if hasDNSProxy {
		setupAndroidDNS(dnsProxySocket)
	}
	if env := resolveAndroidCerts(hasDNSProxy, os.Getenv, isReadableFile, isNonEmptyReadableDir); env.key != "" {
		_ = os.Setenv(env.key, env.value)
	}
}

func probeDNSProxy(socketPath string) bool {
	// Do not use os.Stat: Android SELinux denies getattr on /dev/socket/dnsproxyd
	// for untrusted apps while allowing connectto.
	ctx, cancel := context.WithTimeout(context.Background(), dnsProxyProbeTimeout)
	defer cancel()
	var dialer net.Dialer
	probe, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return false
	}
	_ = probe.Close()
	return true
}

func setupAndroidDNS(socketPath string) {
	dialer := &net.Dialer{}
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			uc, err := dialer.DialContext(ctx, "unix", socketPath)
			if err != nil {
				return nil, err
			}
			return newDNSProxyConn(uc), nil
		},
	}
}

func isReadableFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	return err == nil && !info.IsDir() && info.Size() > 0
}

func isNonEmptyReadableDir(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	entries, err := f.ReadDir(1)
	return err == nil && len(entries) > 0
}
