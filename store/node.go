// Package store runs a Knot replica in its fixed membership.
package store

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/anaregdesign/knot/internal/transport"
	"github.com/anaregdesign/knot/pb/knot/peer/v1/peerv1connect"
	"github.com/anaregdesign/knot/store/internal/config"
	"github.com/anaregdesign/knot/store/internal/core"
	"github.com/anaregdesign/knot/store/internal/disk"
	"github.com/anaregdesign/knot/store/internal/rpc"
	"github.com/anaregdesign/knot/store/internal/telemetry"
)

type node struct {
	db         *disk.DB
	peers      []*rpc.PeerClient
	server     *http.Server
	config     config.Config
	log        *slog.Logger
	foreground *activity
	metrics    *telemetry.Metrics
}

func openNode(ctx context.Context, c config.Config, log *slog.Logger) (*node, error) {
	tlsConfig, err := transport.LoadTLS(c.CA, c.Cert, c.Key)
	if err != nil {
		return nil, err
	}
	if err := rpc.CheckLocalCertificate(tlsConfig.Certificates[0].Leaf, c.Cluster, c.Member); err != nil {
		return nil, err
	}
	marker, err := c.Marker()
	if err != nil {
		return nil, fmt.Errorf("encode fixed configuration: %w", err)
	}
	metrics := telemetry.New()
	db, err := disk.Open(ctx, disk.Options{Directory: c.DB, Configuration: marker,
		Member: c.Member, Members: len(c.Peers), Bootstrap: c.Bootstrap, Observe: metrics.Storage})
	if err != nil {
		return nil, err
	}
	peers := make([]*rpc.PeerClient, len(c.Peers))
	contacts := make([]core.Peer, len(c.Peers))
	for i, endpoint := range c.Peers {
		if uint32(i) != c.Member {
			peers[i] = rpc.NewPeer(tlsConfig, c.Cluster, endpoint, c.Member, uint32(i), c.PeerBackoff)
			contacts[i] = peers[i]
		}
	}
	coordinator, err := core.NewCoordinator(c.Member, db, contacts, c.PhaseTimeout, metrics.Quorum)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	mux := http.NewServeMux()
	public := rpc.StoreHandler{Cluster: c.Cluster, Coordinator: coordinator, Log: log}
	peer := rpc.PeerHandler{Cluster: c.Cluster, Self: c.Member, Members: len(c.Peers), Local: db, Log: log}
	mux.Handle(public.Handler())
	mux.Handle(peer.Handler())
	metrics.Engine(db.CacheCounts, db.AutoReclaimedBytes)
	metricsHandler := metrics.Handler()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if !rpc.IsPublicClient(r.Context(), c.Cluster) {
			http.Error(w, "public client role required", http.StatusForbidden)
			return
		}
		metricsHandler.ServeHTTP(w, r)
	})
	foreground := &activity{quietSince: time.Now()}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != peerv1connect.PeerServiceRepairProcedure && r.URL.Path != "/metrics" {
			defer foreground.begin()()
		}
		mux.ServeHTTP(w, r)
	})

	serverTLS := tlsConfig.Clone()
	serverTLS.ClientCAs = tlsConfig.RootCAs
	serverTLS.ClientAuth = tls.RequireAndVerifyClientCert
	srv := &http.Server{
		TLSConfig: serverTLS, Handler: rpc.WithIdentity(handler),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30*time.Second + 2*c.PhaseTimeout, IdleTimeout: 90 * time.Second,
		ErrorLog:    slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	return &node{db: db, peers: peers, server: srv, config: c, log: log, foreground: foreground, metrics: metrics}, nil
}

func (n *node) close() error {
	for _, peer := range n.peers {
		if peer != nil {
			peer.Close()
		}
	}
	return n.db.Close()
}

func (n *node) serve(ctx context.Context, listener net.Listener) error {
	background, stop := context.WithCancel(ctx)
	worker := make(chan struct{})
	go func() {
		defer close(worker)
		n.maintain(background)
	}()
	defer func() { stop(); <-worker }()
	done := make(chan error, 1)
	go func() { done <- n.server.ServeTLS(listener, "", "") }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		stopping, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := n.server.Shutdown(stopping)
		if err != nil {
			err = errors.Join(err, n.server.Close())
		}
		if serveErr := <-done; !errors.Is(serveErr, http.ErrServerClosed) {
			err = errors.Join(err, serveErr)
		}
		return err
	}
}

// Run starts a replica using only the Store environment settings.
func Run(ctx context.Context, log *slog.Logger) (err error) {
	c, err := config.Load(os.LookupEnv)
	if err != nil {
		return err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", c.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	n, err := openNode(ctx, c, log)
	if err != nil {
		return errors.Join(err, listener.Close())
	}
	defer func() { err = errors.Join(err, n.close()) }()
	log.Info("Knot Store listening", "address", listener.Addr(), "replica", c.Member)
	return n.serve(ctx, listener)
}
