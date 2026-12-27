package main

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/gzhttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func Test_resolveSSRFHostBlocksUnsafeHosts(t *testing.T) {
	tests := []struct {
		host    string
		blocked bool
	}{
		// Private, loopback and link-local IPv4
		{"127.0.0.1", true},
		{"10.0.0.5", true},
		{"172.16.0.1", true},
		{"192.168.1.1", true},
		{"169.254.169.254", true},
		{"100.64.0.1", true},
		// IPv6
		{"::1", true},
		{"fc00::1", true},
		{"::ffff:127.0.0.1", true},
		// Hostname resolving to loopback
		{"localhost", true},
		// Public IPs
		{"8.8.8.8", false},
		{"93.184.216.34", false},
	}
	for _, tt := range tests {
		t.Run(tt.host, func(t *testing.T) {
			_, err := resolveSSRFHost(context.Background(), tt.host)
			if tt.blocked {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func Test_webmentionHTTPClientBlocksPrivateIP(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()
	client := newSSRFProtectedHTTPClient()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	require.NoError(t, err)
	_, err = client.Do(req)
	require.Error(t, err)
}

func Test_ssrfProtectedClientBlocksAttackerControlledSinks(t *testing.T) {
	// Internal "victim" service on loopback that must never be reached
	var hits atomic.Int32
	victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer victim.Close()

	app := &goBlog{
		cfg:            createDefaultTestConfig(t),
		ssrfHTTPClient: newSSRFProtectedHTTPClient(),
	}
	app.cfg.Server.PublicAddress = "https://example.com"
	require.NoError(t, app.initConfig(false))

	// Advisory 1: remote_follow webfinger lookup of an attacker-supplied loopback instance
	_, err := app.apFetchWebfinger(context.Background(), "attacker", "127.0.0.1")
	require.Error(t, err)

	// Advisory 3: outgoing webmention POST to an attacker-advertised loopback endpoint
	err = app.sendWebmention(victim.URL+"/webmention", "https://example.com/post", victim.URL+"/post")
	require.Error(t, err)

	// Advisory 3: webmention endpoint discovery on an attacker-controlled loopback page
	require.Empty(t, app.discoverEndpoint(victim.URL+"/post"))

	require.Zero(t, hits.Load(), "the SSRF-guarded client must not reach loopback services")
}

func Test_verifyMentionBlocksPrivateSource(t *testing.T) {
	app := &goBlog{
		httpClient:     newFakeHttpClient().Client,
		ssrfHTTPClient: newSSRFProtectedHTTPClient(),
		cfg:            createDefaultTestConfig(t),
		d: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// No-op
		}),
	}
	app.cfg.Server.PublicAddress = "https://example.org"
	_ = app.initConfig(false)

	m := &mention{
		Source: "http://127.0.0.1:8080/page",
		Target: "https://example.org/any-post",
	}
	err := app.verifyMention(m)
	require.Error(t, err)
}

func Test_isBlockedNetwork(t *testing.T) {
	assert.True(t, isBlockedNetwork(netip.MustParseAddr("127.0.0.1")))
	assert.True(t, isBlockedNetwork(netip.MustParseAddr("::ffff:10.0.0.1")))
	assert.False(t, isBlockedNetwork(netip.MustParseAddr("8.8.8.8")))
	assert.False(t, isBlockedNetwork(netip.MustParseAddr("2606:4700::1111")))
}

func Test_webmentionSSRFProtection(t *testing.T) {
	// Internal "victim" service on the loopback interface that would receive the SSRF request
	var victimHits atomic.Int32
	victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		victimHits.Add(1)
		_, _ = w.Write([]byte(`<html><body><a href="http://goblog.example/test-post">Link</a></body></html>`))
	}))
	defer victim.Close()

	// Legitimate external source server that actually serves a page linking to the target
	var externalHits atomic.Int32
	externalSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		externalHits.Add(1)
		_, _ = w.Write([]byte(`<html><body><a href="http://goblog.example/test-post">Link</a></body></html>`))
	}))
	defer externalSource.Close()

	app := &goBlog{
		cfg: createDefaultTestConfig(t),
	}
	app.cfg.Server.PublicAddress = "http://goblog.example"

	require.NoError(t, app.initConfig(false))
	require.NoError(t, app.initTemplateStrings())

	// Disable automatic inter-GoBlog mentions so the post hooks don't enqueue extra items
	app.cfg.Webmention.DisableInterGoblogMentions = true
	// Speed up the async webmention queue for testing
	webmentionQueueInterval = 100 * time.Millisecond
	// Set up the real webmention pipeline: SSRF-guarded client + async queue worker
	app.initWebmention()

	// Use a guarded client with the real resolveSSRFHost decision, but route allowed
	// connections to the local externalSource server so the test stays hermetic.
	base := newHTTPTransportBase()
	base.DialContext = newSSRFGuardDialContext(func(ctx context.Context, network, _ string) (net.Conn, error) {
		return newNetDialer().DialContext(ctx, network, externalSource.Listener.Addr().String())
	})
	app.ssrfHTTPClient = &http.Client{
		Timeout:   time.Minute,
		Transport: newAddUserAgentTransport(gzhttp.Transport(base)),
	}

	app.d = app.buildRouter()
	server := httptest.NewServer(app.d)
	defer server.Close()
	t.Cleanup(func() {
		webmentionQueueInterval = 30 * time.Second
		app.shutdown.ShutdownAndWait()
	})

	// Create a target post
	require.NoError(t, app.createPost(&post{Path: "/test-post"}))

	postWebmention := func(source, target string) {
		form := url.Values{}
		form.Set("source", source)
		form.Set("target", target)
		resp, err := http.PostForm(server.URL+webmentionPath, form)
		require.NoError(t, err)
		require.Equal(t, http.StatusAccepted, resp.StatusCode)
		_ = resp.Body.Close()
	}
	waitForQueue := func() {
		require.Eventually(t, func() bool {
			qi, err := app.peekQueue(context.Background(), "wm")
			return err == nil && qi == nil
		}, 10*time.Second, 50*time.Millisecond, "webmention queue should be drained")
	}

	// SSRF attempt: source points to an internal loopback service
	postWebmention(victim.URL+"/page", "http://goblog.example/test-post")
	waitForQueue()
	require.Zero(t, victimHits.Load(), "internal service must not be reached via the webmention source")
	mentions, err := app.getWebmentions(&webmentionsRequestConfig{target: "http://goblog.example/test-post"})
	require.NoError(t, err)
	require.Empty(t, mentions, "webmention from a blocked source must not be stored")

	// Legitimate external source: the page is actually fetched and the webmention verified
	postWebmention("http://8.8.8.8/source-page", "http://goblog.example/test-post")
	waitForQueue()
	require.Equal(t, int32(1), externalHits.Load(), "legitimate external source should be fetched")
	require.Zero(t, victimHits.Load(), "internal service must still not be reached")
	mentions, err = app.getWebmentions(&webmentionsRequestConfig{target: "http://goblog.example/test-post"})
	require.NoError(t, err)
	require.Len(t, mentions, 1, "webmention from a legitimate external source should be stored")
	require.Equal(t, "http://8.8.8.8/source-page", mentions[0].Source)
	require.Equal(t, webmentionStatusVerified, mentions[0].Status)
}

type testDNSServer struct {
	pc      net.PacketConn
	queries atomic.Int32
	respond func(query int32) []netip.Addr
}

// startTestDNSServer runs a minimal UDP DNS server that answers A queries using
// respond, where query is the 1-based number of the A query. AAAA queries are
// answered with an empty NOERROR response.
func startTestDNSServer(t *testing.T, respond func(query int32) []netip.Addr) *testDNSServer {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	server := &testDNSServer{pc: pc, respond: respond}
	t.Cleanup(func() { _ = pc.Close() })
	go func() {
		buf := make([]byte, 512)
		for {
			n, addr, readErr := pc.ReadFrom(buf)
			if readErr != nil {
				return
			}
			q := append([]byte(nil), buf[:n]...)
			if len(q) < 12 {
				continue
			}
			i := 12
			valid := true
			for i < len(q) && q[i] != 0 {
				if q[i] > 63 || i+int(q[i])+1 > len(q) {
					valid = false
					break
				}
				i += int(q[i]) + 1
			}
			if !valid || i+5 > len(q) {
				continue
			}
			qend := i + 5
			qtype := binary.BigEndian.Uint16(q[i+1 : i+3])
			resp := []byte{q[0], q[1], 0x81, 0x80, q[4], q[5], 0, 0, 0, 0, 0, 0}
			var answers []byte
			var answerCount uint16
			if qtype == 1 {
				for _, ip := range server.respond(server.queries.Add(1)) {
					ip = ip.Unmap()
					if !ip.Is4() {
						continue
					}
					ip4 := ip.As4()
					answers = append(answers,
						0xc0, 0x0c, // pointer to the question name
						0x00, 0x01, // TYPE A
						0x00, 0x01, // CLASS IN
						0x00, 0x00, 0x00, 0x00, // TTL 0
						0x00, 0x04, // RDLENGTH
						ip4[0], ip4[1], ip4[2], ip4[3],
					)
					answerCount++
				}
			}
			binary.BigEndian.PutUint16(resp[6:8], answerCount)
			resp = append(resp, q[12:qend]...)
			resp = append(resp, answers...)
			_, _ = pc.WriteTo(resp, addr)
		}
	}()
	return server
}

func useTestResolver(t *testing.T, server *testDNSServer) {
	t.Helper()
	original := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "udp", server.pc.LocalAddr().String())
		},
	}
	t.Cleanup(func() { net.DefaultResolver = original })
}

func Test_resolveSSRFHost(t *testing.T) {
	t.Run("literal public IPv4", func(t *testing.T) {
		ips, err := resolveSSRFHost(context.Background(), "93.184.216.34")
		require.NoError(t, err)
		require.Equal(t, []netip.Addr{netip.MustParseAddr("93.184.216.34")}, ips)
	})

	t.Run("literal public IPv4-mapped IPv6", func(t *testing.T) {
		ips, err := resolveSSRFHost(context.Background(), "::ffff:93.184.216.34")
		require.NoError(t, err)
		require.Equal(t, []netip.Addr{netip.MustParseAddr("93.184.216.34")}, ips)
	})

	t.Run("literal blocked IPv4", func(t *testing.T) {
		_, err := resolveSSRFHost(context.Background(), "127.0.0.1")
		require.ErrorContains(t, err, "blocked IP address")
	})

	t.Run("literal blocked IPv4-mapped IPv6", func(t *testing.T) {
		_, err := resolveSSRFHost(context.Background(), "::ffff:127.0.0.1")
		require.ErrorContains(t, err, "blocked IP address")
	})

	t.Run("hostname with public addresses", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("93.184.216.35"),
			}
		})
		useTestResolver(t, server)

		ips, err := resolveSSRFHost(context.Background(), "public.test")
		require.NoError(t, err)
		require.ElementsMatch(t, []netip.Addr{
			netip.MustParseAddr("93.184.216.34"),
			netip.MustParseAddr("93.184.216.35"),
		}, ips)
		require.Equal(t, int32(1), server.queries.Load())
	})

	t.Run("hostname resolving to blocked address", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		})
		useTestResolver(t, server)

		_, err := resolveSSRFHost(context.Background(), "internal.test")
		require.ErrorContains(t, err, "resolves to blocked IP address 127.0.0.1")
		require.Equal(t, int32(1), server.queries.Load())
	})

	t.Run("hostname resolving to mixed public and blocked addresses", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("10.0.0.1"),
			}
		})
		useTestResolver(t, server)

		_, err := resolveSSRFHost(context.Background(), "mixed.test")
		require.ErrorContains(t, err, "resolves to blocked IP address 10.0.0.1")
	})

	t.Run("hostname without addresses", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return nil
		})
		useTestResolver(t, server)

		_, err := resolveSSRFHost(context.Background(), "empty.test")
		require.Error(t, err)
	})

	t.Run("lookup error with canceled context", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}
		})
		useTestResolver(t, server)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := resolveSSRFHost(ctx, "canceled.test")
		require.Error(t, err)
	})
}

func Test_newSSRFGuardDialContextPinsResolvedIP(t *testing.T) {
	// First DNS answer is a public IP, every later answer is loopback, which is
	// the classic DNS rebinding sequence.
	server := startTestDNSServer(t, func(query int32) []netip.Addr {
		if query == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	})
	useTestResolver(t, server)

	var dialed []string
	guard := newSSRFGuardDialContext(func(_ context.Context, _ string, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		c1, c2 := net.Pipe()
		_ = c2.Close()
		return c1, nil
	})

	conn, err := guard(context.Background(), "tcp", "rebind.test:80")
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.Equal(t, []string{"93.184.216.34:80"}, dialed)
	require.Equal(t, int32(1), server.queries.Load(), "DNS must be resolved exactly once")
}

func Test_newSSRFGuardDialContext(t *testing.T) {
	t.Run("dials next resolved IP when the first fails", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("93.184.216.35"),
			}
		})
		useTestResolver(t, server)

		var dialed []string
		guard := newSSRFGuardDialContext(func(_ context.Context, _ string, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			if len(dialed) == 1 {
				return nil, errors.New("first address unreachable")
			}
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		})

		conn, err := guard(context.Background(), "tcp", "multi.test:443")
		require.NoError(t, err)
		require.NoError(t, conn.Close())
		require.Len(t, dialed, 2)
		require.NotEqual(t, dialed[0], dialed[1])
		require.ElementsMatch(t, []string{"93.184.216.34:443", "93.184.216.35:443"}, dialed)
	})

	t.Run("returns last error when all resolved IPs fail", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("93.184.216.35"),
			}
		})
		useTestResolver(t, server)

		firstErr := errors.New("first error")
		lastErr := errors.New("last error")
		attempts := 0
		var dialed []string
		guard := newSSRFGuardDialContext(func(_ context.Context, _ string, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			attempts++
			if attempts == 1 {
				return nil, firstErr
			}
			return nil, lastErr
		})

		_, err := guard(context.Background(), "tcp", "multi.test:443")
		require.ErrorIs(t, err, lastErr)
		require.Len(t, dialed, 2)
		require.NotEqual(t, dialed[0], dialed[1])
	})

	t.Run("does not dial when hostname resolves to blocked address", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		})
		useTestResolver(t, server)

		called := false
		guard := newSSRFGuardDialContext(func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not be called")
		})

		_, err := guard(context.Background(), "tcp", "internal.test:80")
		require.ErrorContains(t, err, "resolves to blocked IP address")
		require.False(t, called)
	})

	t.Run("does not dial literal blocked IP", func(t *testing.T) {
		called := false
		guard := newSSRFGuardDialContext(func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not be called")
		})

		_, err := guard(context.Background(), "tcp", "127.0.0.1:80")
		require.ErrorContains(t, err, "blocked IP address")
		require.False(t, called)
	})

	t.Run("rejects invalid address", func(t *testing.T) {
		called := false
		guard := newSSRFGuardDialContext(func(context.Context, string, string) (net.Conn, error) {
			called = true
			return nil, errors.New("must not be called")
		})

		_, err := guard(context.Background(), "tcp", "missing-port")
		require.Error(t, err)
		require.False(t, called)
	})

	t.Run("dials literal public IPv4", func(t *testing.T) {
		var dialed []string
		guard := newSSRFGuardDialContext(func(_ context.Context, _ string, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		})

		conn, err := guard(context.Background(), "tcp", "93.184.216.34:443")
		require.NoError(t, err)
		require.NoError(t, conn.Close())
		require.Equal(t, []string{"93.184.216.34:443"}, dialed)
	})

	t.Run("dials literal public IPv6", func(t *testing.T) {
		var dialed []string
		guard := newSSRFGuardDialContext(func(_ context.Context, _ string, addr string) (net.Conn, error) {
			dialed = append(dialed, addr)
			c1, c2 := net.Pipe()
			_ = c2.Close()
			return c1, nil
		})

		conn, err := guard(context.Background(), "tcp", "[2606:4700::1111]:443")
		require.NoError(t, err)
		require.NoError(t, conn.Close())
		require.Equal(t, []string{"[2606:4700::1111]:443"}, dialed)
	})

	t.Run("stops trying addresses after context cancellation", func(t *testing.T) {
		server := startTestDNSServer(t, func(int32) []netip.Addr {
			return []netip.Addr{
				netip.MustParseAddr("93.184.216.34"),
				netip.MustParseAddr("93.184.216.35"),
			}
		})
		useTestResolver(t, server)

		ctx, cancel := context.WithCancel(context.Background())
		attempts := 0
		guard := newSSRFGuardDialContext(func(_ context.Context, _, _ string) (net.Conn, error) {
			attempts++
			cancel()
			return nil, ctx.Err()
		})

		_, err := guard(ctx, "tcp", "multi.test:443")
		require.Error(t, err)
		require.Equal(t, 1, attempts)
	})
}

func Test_ssrfProtectedClientResistsDNSRebinding(t *testing.T) {
	var victimHits atomic.Int32
	victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		victimHits.Add(1)
		_, _ = w.Write([]byte("INTERNAL_REBIND_SECRET=OK"))
	}))
	defer victim.Close()

	server := startTestDNSServer(t, func(query int32) []netip.Addr {
		if query == 1 {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
	})
	useTestResolver(t, server)

	base := newHTTPTransportBase()
	base.Proxy = nil
	base.DialContext = newSSRFGuardDialContext(func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		// Model the OS resolver: a hostname would trigger a second DNS lookup,
		// which is what an attacker uses to return a loopback address.
		if _, parseErr := netip.ParseAddr(host); parseErr != nil {
			ips, lookupErr := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if lookupErr != nil {
				return nil, lookupErr
			}
			host = ips[0].String()
		}
		if ip, parseErr := netip.ParseAddr(host); parseErr == nil && ip.IsLoopback() {
			return newNetDialer().DialContext(ctx, network, victim.Listener.Addr().String())
		}
		return nil, errors.New("simulated unreachable external address")
	})
	client := &http.Client{
		Timeout:   time.Minute,
		Transport: newAddUserAgentTransport(gzhttp.Transport(base)),
	}

	_, err := client.Get("http://rebind.test:8080/secret")
	require.Error(t, err)
	require.Zero(t, victimHits.Load(), "DNS rebinding must not reach loopback services")
	require.Equal(t, int32(1), server.queries.Load(), "DNS must be resolved exactly once")
}
