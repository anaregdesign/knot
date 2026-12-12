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
	return c, nil
}

func (c Config) Marker() ([]byte, error) {
	return json.Marshal(struct {
		Cluster string
		Peers   []string
	}{c.Cluster, c.Peers})
}
