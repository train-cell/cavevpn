package updates

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"syscall"
	"time"
)

// newClient makes a client that only speaks TLS to addresses the check allows.
// The agent has high privileges and sits inside the home network, so a
// redirect must not be able to point it at a router or at this computer.
func newClient(allowed func(netip.Addr) bool) *http.Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// Runs after the name was resolved, so a name cannot hide an address.
		Control: func(_, address string, _ syscall.RawConn) error {
			at, err := netip.ParseAddrPort(address)
			if err != nil || !allowed(at.Addr().Unmap()) {
				return errors.New("address refused")
			}
			return nil
		},
	}
	return &http.Client{
		Transport: &http.Transport{
			DialContext:            dialer.DialContext,
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			TLSHandshakeTimeout:    10 * time.Second,
			ResponseHeaderTimeout:  15 * time.Second,
			MaxResponseHeaderBytes: 64 << 10,
			ForceAttemptHTTP2:      true,
			DisableKeepAlives:      true,
			DisableCompression:     true,
		},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 3 || r.URL.Scheme != "https" {
				return errors.New("redirect refused")
			}
			r.Header.Del("Referer")
			return nil
		},
	}
}

// carriers is address space of providers, also used by overlay networks.
var carriers = netip.MustParsePrefix("100.64.0.0/10")

func public(a netip.Addr) bool {
	return a.IsGlobalUnicast() && !a.IsPrivate() && !carriers.Contains(a)
}

// get opens a file below the source. It says nothing about this computer.
func (m *Module) get(ctx context.Context, elements ...string) (*http.Response, error) {
	source, err := url.Parse(m.options.Source)
	if err != nil || source.Scheme != "https" || source.Host == "" || source.User != nil {
		return nil, errors.New("bad source")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, source.JoinPath(elements...).String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "cavevpn")
	request.Header.Set("Accept-Encoding", "identity")
	response, err := m.client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, errors.New("not available")
	}
	return response, nil
}

func (m *Module) fetchManifest(ctx context.Context, channel string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	response, err := m.get(ctx, channel, platformOf(channel)+".json")
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return io.ReadAll(io.LimitReader(response.Body, mostManifest+1))
}

// download writes the package to path and compares it with its manifest. It
// stops as soon as the server sends more than was signed.
func (m *Module) download(ctx context.Context, manifest *Manifest, path string) string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	response, err := m.get(ctx, manifest.Channel, manifest.File)
	if err != nil {
		return Unreachable
	}
	defer response.Body.Close()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return diskReason(err)
	}
	defer file.Close()
	m.step("download-open")
	digest := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(response.Body, manifest.Size+1))
	if err != nil {
		if diskReason(err) == NoSpace {
			return NoSpace
		}
		return Unreachable
	}
	if written != manifest.Size || hex.EncodeToString(digest.Sum(nil)) != manifest.SHA256 {
		return Damaged
	}
	if err := file.Sync(); err != nil {
		return diskReason(err)
	}
	return ""
}

func diskReason(err error) string {
	if errors.Is(err, syscall.ENOSPC) {
		return NoSpace
	}
	return Interrupted
}
