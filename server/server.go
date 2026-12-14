package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	dns "codeberg.org/miekg/dns"
	"github.com/abh/geodns/v3/appconfig"
	"github.com/abh/geodns/v3/monitor"
	"github.com/abh/geodns/v3/querylog"
	"github.com/abh/geodns/v3/zones"
	"go.ntppool.org/common/version"

	"github.com/prometheus/client_golang/prometheus"
)

type serverMetrics struct {
	Queries *prometheus.CounterVec
}

// Server ...
type Server struct {
	PublicDebugQueries bool
	DetailedMetrics    bool

	queryLogger querylog.QueryLogger
	mux         *dns.ServeMux
	info        *monitor.ServerInfo
	metrics     *serverMetrics

	lock      sync.Mutex
	listeners map[string]*listener
	closed    bool // set by Shutdown; no new listeners are started after
}

// listener holds the udp and tcp servers for one listen address
type listener struct {
	servers []*dns.Server
}

// NewServer ...
func NewServer(config *appconfig.AppConfig, si *monitor.ServerInfo) *Server {
	mux := dns.NewServeMux()

	queries := prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "dns_queries_total",
			Help: "Number of served queries",
		},
		[]string{"zone", "qtype", "qname", "rcode"},
	)
	prometheus.MustRegister(queries)

	version.RegisterMetric("geodns", prometheus.DefaultRegisterer)

	instanceInfo := prometheus.NewGaugeVec(
		prometheus.GaugeOpts{
			Name: "geodns_instance_info",
			Help: "GeoDNS instance information",
		},
		[]string{"ID", "IP", "Group"},
	)
	prometheus.MustRegister(instanceInfo)
	group := ""
	if len(si.Groups) > 0 {
		group = si.Groups[0]
	}
	instanceInfo.WithLabelValues(si.ID, si.IP, group).Set(1)

	startTime := prometheus.NewGauge(
		prometheus.GaugeOpts{
			Name: "geodns_start_time_seconds",
			Help: "Unix time process started",
		},
	)
	prometheus.MustRegister(startTime)

	nano := si.Started.UnixNano()
	startTime.Set(float64(nano) / 1e9)

	metrics := &serverMetrics{
		Queries: queries,
	}

	return &Server{
		PublicDebugQueries: appconfig.Config.DNS.PublicDebugQueries,
		DetailedMetrics:    appconfig.Config.DNS.DetailedMetrics,

		mux:       mux,
		info:      si,
		metrics:   metrics,
		listeners: map[string]*listener{},
	}
}

// SetQueryLogger configures the query logger. For now it only supports writing to
// a file (and all zones get logged to the same file).
func (srv *Server) SetQueryLogger(logger querylog.QueryLogger) {
	srv.queryLogger = logger
}

// Add adds the Zone to be handled under the specified name
func (srv *Server) Add(name string, zone *zones.Zone) {
	// v2 ServeMux requires patterns to be in canonical form (FQDN with trailing dot)
	if !strings.HasSuffix(name, ".") {
		name = name + "."
	}
	srv.mux.HandleFunc(name, srv.setupServerFunc(zone))
}

// Remove removes the zone name from being handled by the server
func (srv *Server) Remove(name string) {
	// v2 ServeMux requires patterns to be in canonical form (FQDN with trailing dot)
	if !strings.HasSuffix(name, ".") {
		name = name + "."
	}
	srv.mux.HandleRemove(name)
}

func (srv *Server) setupServerFunc(zone *zones.Zone) func(context.Context, dns.ResponseWriter, *dns.Msg) {
	return func(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) {
		srv.serve(ctx, w, r, zone)
	}
}

// ServeDNS calls ServeDNS in the dns package
func (srv *Server) ServeDNS(ctx context.Context, w dns.ResponseWriter, r *dns.Msg) {
	srv.mux.ServeDNS(ctx, w, r)
}

// startDNSServer starts a DNS server for the address and protocol and
// waits until it is listening, so bind errors are returned to the caller.
// The returned server can be stopped with Shutdown.
func (srv *Server) startDNSServer(addr, prot string) (*dns.Server, error) {
	started := make(chan struct{})
	errc := make(chan error, 1)

	server := &dns.Server{
		Addr:              addr,
		Net:               prot,
		Handler:           srv,
		NotifyStartedFunc: func(context.Context) { close(started) },
	}

	go func() {
		errc <- server.ListenAndServe()
	}()

	select {
	case <-started:
		return server, nil
	case err := <-errc:
		if err == nil {
			err = errors.New("server exited before starting")
		}
		return nil, err
	}
}

// startListener starts udp and tcp servers for addr (host:port). If either
// fails to start, nothing is left running and the error is returned.
func (srv *Server) startListener(addr string) error {
	l := &listener{}
	for _, prot := range []string{"udp", "tcp"} {
		server, err := srv.startDNSServer(addr, prot)
		if err != nil {
			l.shutdown()
			return fmt.Errorf("%s %s: %w", addr, prot, err)
		}
		l.servers = append(l.servers, server)
	}

	log.Printf("Opening on %s", addr)

	srv.listeners[addr] = l
	return nil
}

// stopListener shuts down the servers for addr, if any.
func (srv *Server) stopListener(addr string) {
	l, ok := srv.listeners[addr]
	if !ok {
		return
	}
	log.Printf("Closing on %s", addr)
	l.shutdown()
	delete(srv.listeners, addr)
}

func (l *listener) shutdown() {
	for _, server := range l.servers {
		// the timeout is currently not used by miekg/dns, but
		// pass one in case it gets implemented
		timeoutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		server.Shutdown(timeoutCtx)
		cancel()
	}
}

// SetListenAddrs makes the server listen on exactly the given addresses
// (host:port). Listeners for addresses no longer in the list are shut down
// and listeners for new addresses are started. Addresses that fail to bind
// are logged and returned; calling SetListenAddrs again retries them.
func (srv *Server) SetListenAddrs(addrs []string) (failed []string) {
	srv.lock.Lock()
	defer srv.lock.Unlock()

	if srv.closed {
		return nil
	}

	want := make(map[string]bool, len(addrs))
	for _, addr := range addrs {
		want[addr] = true
	}

	for addr := range srv.listeners {
		if !want[addr] {
			srv.stopListener(addr)
		}
	}

	for _, addr := range addrs {
		if _, ok := srv.listeners[addr]; ok {
			continue
		}
		if err := srv.startListener(addr); err != nil {
			log.Printf("geodns: failed to setup %s", err)
			failed = append(failed, addr)
		}
	}

	return failed
}

// ListenAndServe starts the DNS server on the specified IP
// (both tcp and udp). It returns an error if the server
// can't be started, otherwise it blocks until ctx is done.
func (srv *Server) ListenAndServe(ctx context.Context, ip string) error {
	srv.lock.Lock()
	err := errors.New("server is shut down")
	if !srv.closed {
		err = srv.startListener(ip)
	}
	srv.lock.Unlock()
	if err != nil {
		log.Printf("geodns: failed to setup %s", err)
		return err
	}

	// the servers will be shutdown when Shutdown() is called
	<-ctx.Done()
	return nil
}

// Shutdown gracefully shuts down the server
func (srv *Server) Shutdown() error {
	var errs []error

	srv.lock.Lock()
	srv.closed = true
	for addr := range srv.listeners {
		srv.stopListener(addr)
	}
	srv.lock.Unlock()

	if srv.queryLogger != nil {
		err := srv.queryLogger.Close()
		if err != nil {
			errs = append(errs, err)
		}
	}

	err := errors.Join(errs...)

	return err
}
