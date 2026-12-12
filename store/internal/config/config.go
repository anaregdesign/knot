package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/anaregdesign/knot/internal/transport"
	"github.com/anaregdesign/knot/store/internal/core"
)

type Config struct {
	Cluster, Listen, DB, CA, Cert, Key string
	Member                             uint32
	Peers                              []string
	Bootstrap                          bool
	PhaseTimeout                       time.Duration
	RepairInterval, PeerBackoff        time.Duration
	RepairPage                         int
	CompactMode                        string
	CompactInterval, CompactIdle       time.Duration
	CompactReserve                     uint64
}

func Load(lookup func(string) (string, bool)) (Config, error) {
	env := func(name, fallback string) string {
		if v, ok := lookup(name); ok {
			return v
		}
		return fallback
	}
	c := Config{
		Cluster: env("KNOT_CLUSTER", ""), DB: env("KNOT_DB", ""),
		CA: env("KNOT_CA", ""), Cert: env("KNOT_CERT", ""), Key: env("KNOT_KEY", ""),
		Listen: env("KNOT_LISTEN", ":8443"),
	}
	if !transport.NameOK(c.Cluster) {
		return c, fmt.Errorf("KNOT_CLUSTER must be a valid cluster name")
	}
	if c.DB == "" || c.CA == "" || c.Cert == "" || c.Key == "" || c.Listen == "" {
		return c, fmt.Errorf("KNOT_DB, KNOT_CA, KNOT_CERT, KNOT_KEY and KNOT_LISTEN must be nonempty")
	}
	seen := make(map[string]bool)
	for raw := range strings.SplitSeq(env("KNOT_PEERS", ""), ",") {
		endpoint, err := transport.Endpoint(strings.TrimSpace(raw))
		if err != nil {
			return c, fmt.Errorf("KNOT_PEERS: %w", err)
		}
		if seen[endpoint] || len(c.Peers) == core.MaxMembers {
			return c, fmt.Errorf("KNOT_PEERS must contain 1–%d distinct endpoints", core.MaxMembers)
		}
		seen[endpoint] = true
		c.Peers = append(c.Peers, endpoint)
	}
	id, err := strconv.ParseUint(env("KNOT_MEMBER_ID", ""), 10, 32)
	if err != nil || id >= uint64(len(c.Peers)) {
		return c, fmt.Errorf("KNOT_MEMBER_ID is not an index in KNOT_PEERS")
	}
	c.Member = uint32(id)
	if c.Bootstrap, err = strconv.ParseBool(env("KNOT_BOOTSTRAP", "false")); err != nil {
		return c, fmt.Errorf("KNOT_BOOTSTRAP: %w", err)
	}
	if c.PhaseTimeout, err = time.ParseDuration(env("KNOT_PHASE_TIMEOUT", "2s")); err != nil ||
		c.PhaseTimeout <= 0 || c.PhaseTimeout > time.Minute {
		return c, fmt.Errorf("KNOT_PHASE_TIMEOUT must be a duration in (0, 1m]")
	}
	for _, duration := range []struct {
		name, fallback string
		target         *time.Duration
	}{
		{"KNOT_REPAIR_INTERVAL", "1s", &c.RepairInterval},
		{"KNOT_PEER_BACKOFF", "500ms", &c.PeerBackoff},
		{"KNOT_COMPACT_INTERVAL", "5m", &c.CompactInterval},
		{"KNOT_COMPACT_IDLE", "2s", &c.CompactIdle},
	} {
		v, err := time.ParseDuration(env(duration.name, duration.fallback))
		if err != nil || v <= 0 {
			return c, fmt.Errorf("%s must be a positive duration", duration.name)
		}
		*duration.target = v
	}
	if c.PeerBackoff > time.Minute {
		return c, fmt.Errorf("KNOT_PEER_BACKOFF may not exceed 1m")
	}
	if c.RepairPage, err = strconv.Atoi(env("KNOT_REPAIR_PAGE", "16")); err != nil ||
		c.RepairPage < 1 || c.RepairPage > 64 {
		return c, fmt.Errorf("KNOT_REPAIR_PAGE must be between 1 and 64")
	}
	switch c.CompactMode = env("KNOT_COMPACT_MODE", "off"); c.CompactMode {
	case "off", "ordinary", "key-order":
	default:
		return c, fmt.Errorf("KNOT_COMPACT_MODE must be off, ordinary, or key-order")
	}
	if c.CompactReserve, err = strconv.ParseUint(env("KNOT_COMPACT_RESERVE_BYTES", "268435456"), 10, 64); err != nil {
		return c, fmt.Errorf("KNOT_COMPACT_RESERVE_BYTES: %w", err)
	}
	return c, nil
}

func (c Config) Marker() ([]byte, error) {
	return json.Marshal(struct {
		Cluster string
		Peers   []string
	}{c.Cluster, c.Peers})
}
