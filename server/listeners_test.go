package server

import (
	"context"
	"testing"
	"time"

	dns "codeberg.org/miekg/dns"
	"codeberg.org/miekg/dns/dnsutil"
	"github.com/stretchr/testify/assert"
)

const (
	listenV4 = "127.0.0.1:8854"
	listenV6 = "[::1]:8854"
)

// newListenerTestServer returns a Server without metrics (NewServer can
// only be called once per process) and without zones; queries get a
// reply from the empty mux, which is enough to see that it's listening.
func newListenerTestServer() *Server {
	return &Server{
		mux:       dns.NewServeMux(),
		listeners: map[string]*listener{},
	}
}

func answers(addr, prot string) bool {
	msg := new(dns.Msg)
	dnsutil.SetQuestion(msg, "example.com.", dns.TypeA)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := dns.Exchange(ctx, msg, prot, addr)
	return err == nil
}

func TestSetListenAddrs(t *testing.T) {
	srv := newListenerTestServer()

	failed := srv.SetListenAddrs([]string{listenV4})
	assert.Empty(t, failed)
	assert.True(t, answers(listenV4, "udp"), "v4 udp")
	assert.True(t, answers(listenV4, "tcp"), "v4 tcp")
	assert.False(t, answers(listenV6, "tcp"), "v6 not listening yet")

	// adding an address keeps the existing listener
	failed = srv.SetListenAddrs([]string{listenV4, listenV6})
	assert.Empty(t, failed)
	assert.True(t, answers(listenV4, "udp"), "v4 udp")
	assert.True(t, answers(listenV6, "udp"), "v6 udp")
	assert.True(t, answers(listenV6, "tcp"), "v6 tcp")

	// removing an address stops only that listener
	failed = srv.SetListenAddrs([]string{listenV6})
	assert.Empty(t, failed)
	assert.False(t, answers(listenV4, "tcp"), "v4 stopped")
	assert.True(t, answers(listenV6, "udp"), "v6 udp")

	// an address that isn't configured on the host fails to bind,
	// without affecting the other listeners
	bad := "192.0.2.1:8854"
	failed = srv.SetListenAddrs([]string{listenV6, bad})
	assert.Equal(t, []string{bad}, failed)
	assert.True(t, answers(listenV6, "udp"), "v6 udp")

	// the failed address is retried on the next call
	failed = srv.SetListenAddrs([]string{listenV6, bad})
	assert.Equal(t, []string{bad}, failed)

	// a previously stopped address can be re-added
	failed = srv.SetListenAddrs([]string{listenV4, listenV6})
	assert.Empty(t, failed)
	assert.True(t, answers(listenV4, "udp"), "v4 udp again")

	assert.NoError(t, srv.Shutdown())
	assert.False(t, answers(listenV4, "tcp"), "v4 shut down")
	assert.False(t, answers(listenV6, "tcp"), "v6 shut down")

	// no listeners are started after Shutdown
	failed = srv.SetListenAddrs([]string{listenV4})
	assert.Empty(t, failed)
	assert.False(t, answers(listenV4, "tcp"), "not restarted after shutdown")
}
